"""Isolated Linux mobile recorder smoke test. Put sentinel, mediamtx and ffmpeg on PATH."""
import hashlib
import json
import os
from pathlib import Path
import secrets
import shutil
import sqlite3
import subprocess
import tempfile
import time
from urllib.request import Request, urlopen

processes = []
token = ""


def start(name, *args, **env):
    with (root / (name + ".log")).open("ab") as log:
        proc = subprocess.Popen(args, env={**os.environ, **env}, stdout=log, stderr=log)
    processes.append(proc)
    return proc


def stop(proc):
    if proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(timeout=8)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()


def api(path, body=None, method=None):
    req = Request("http://127.0.0.1:39090/api/" + path,
                  None if body is None else json.dumps(body).encode(),
                  {"Content-Type": "application/json", "Authorization": "Bearer " + token}, method=method)
    with urlopen(req, timeout=4) as response:
        return json.loads(response.read() or "{}")


def wait(check, label, timeout=25):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if check():
            return
        time.sleep(.1)
    raise RuntimeError("timeout waiting for " + label)


def management():
    proc = start("ms", "sentinel", "-role", "management", "-data", str(root / "ms"),
                 "-listen", "127.0.0.1:39090", "-control-listen", "127.0.0.1:39091",
                 "-control-hosts", "127.0.0.1", "-webrtc-port", "0")
    def ready():
        assert proc.poll() is None
        try:
            return api("v1/status")
        except OSError:
            return False
    wait(ready, "management")
    return proc


def onboard(*args):
    return start("device", "sentinel", "-role", "recording", "-data", str(root / "device"),
                 "-listen", "127.0.0.1:39092", "-management", "https://127.0.0.1:39091",
                 "-video-url", "http://127.0.0.1:39092", "-webrtc-port", "0", *args,
                 PATH=str(root) + os.pathsep + os.environ["PATH"], SENTINEL_ONBOARD="1",
                 SENTINEL_MANAGED_ONBOARD_FIXTURE="1", SENTINEL_MEDIAMTX_PORTS="39100,39101,39102")


def publish():
    return start("source", "ffmpeg", "-loglevel", "error", "-re", "-f", "lavfi",
                 "-i", "testsrc2=size=160x90:rate=10", "-c:v", "libx264", "-bf", "0",
                 "-g", "10", "-f", "rtsp", "-rtsp_transport", "tcp", source)


def run():
    global token
    conf = root / "fake.yml"
    conf.write_text("""api: no
rtmp: no
hls: no
webrtc: no
srt: no
moq: no
playback: no
rtspAddress: 127.0.0.1:39093
rtspTransports: [tcp]
paths:
  all_others:
""")
    fake = start("fake", "mediamtx", str(conf))
    ms = management()
    assert fake.poll() is None
    auth = {"name": "testowner", "password": secrets.token_urlsafe(24)}
    api("v1/setup", auth)
    token = api("v2/auth/token", dict(auth, grantType="password"))["accessToken"]
    enrollment = api("v2/recording-servers/enrollment-tokens", {"name": "onboard"})
    device = onboard("-enroll", enrollment["token"])
    def connected():
        return [s for s in api("v2/recording-servers")["items"]
                if s["online"] and s["capabilities"].get("onboard")]
    wait(connected, "enrollment")
    pub = publish()
    time.sleep(1)
    cam = api("v2/cameras", {"name": "Synthetic", "mobile": {}, "rtspUrl": source,
                             "recorderId": connected()[0]["id"]})["id"]
    folder = root / "device" / "recordings" / cam
    def files():
        return [p for p in folder.glob("*Z.mp4") if p.stat().st_size > 10000]
    def count():
        with sqlite3.connect(root / "ms" / "sentinel.db") as db:
            return db.execute("SELECT count(*) FROM mobile_segments WHERE camera_id=?", (cam,)).fetchone()[0]
    wait(files, "recording")
    start_time = time.monotonic()
    stop(pub)
    wait(lambda: count() == 1, "connected registration")
    print("publisher stop to inventory (seconds)", round(time.monotonic() - start_time, 3), flush=True)
    stop(ms)
    stop(device)
    pub = publish()
    time.sleep(1)
    device = onboard()
    wait(lambda: len(files()) == 2, "offline restart")
    stop(pub)
    time.sleep(2)
    ms = management()
    wait(lambda: count() == 2, "reconciled inventory", 60)
    stop(device)
    wait(lambda: not connected(), "disconnect")
    now = int(time.time() * 1000)
    timeline = api(f"v2/cameras/{cam}/timeline?from={now-300000}&to={now+10000}")
    assert not timeline["spans"] and len(timeline["pending"]) == 2
    assert all(p.get("location") == "unavailable" for p in timeline["pending"])
    for path in files():
        subprocess.run(["ffmpeg", "-v", "error", "-xerror", "-i", str(path), "-f", "null", "-"], check=True)
    print("two decodable files, two offline spans", flush=True)
    # Simulate NetworkManager responses only within the disposable device
    # process. Routing, TLS, the transfer and both databases are real.
    network = "84c49eb4-7813-4b43-a908-e5643d83ba29"
    nm = root / "nmcli"
    nm.write_text(f'#!/bin/sh\nprintf "ethernet\\n{network}\\n"\ncat "{root}/metered"\n')
    nm.chmod(0o700)
    (root / "metered").write_text("yes")
    enrollment = api("v2/recording-servers/enrollment-tokens", {"name": "archive"})
    start("archive", "sentinel", "-role", "recording", "-data", str(root / "archive"),
          "-listen", "127.0.0.1:39094", "-management", "https://127.0.0.1:39091",
          "-video-url", "http://127.0.0.1:39094", "-webrtc-port", "0",
          "-enroll", enrollment["token"], SENTINEL_MEDIAMTX_PORTS="39110,39111,39112")
    def target():
        return [s for s in api("v2/recording-servers")["items"] if s["online"] and s["name"] == "archive"]
    wait(target, "archive enrollment")
    policy = {"automaticArchive": True, "archiveRecorderId": target()[0]["id"],
              "approvedNetworks": [network], "retention": "keep"}
    api("v2/cameras/" + cam, {"mobile": policy}, "PATCH")
    device = onboard()
    wait(connected, "device reconnect")
    archived = root / "archive" / "recordings" / cam
    time.sleep(4)
    assert not archived.exists() or not list(archived.iterdir())
    original = {p.name: hashlib.sha256(p.read_bytes()).hexdigest() for p in files()}
    assert len(original) == 2
    (root / "metered").write_text("no")
    def committed():
        with sqlite3.connect(root / "ms" / "sentinel.db") as db:
            return db.execute("SELECT count(*) FROM mobile_segments WHERE committed_at IS NOT NULL").fetchone()[0]
    wait(lambda: committed() == 2, "verified archive", 45)
    assert len(files()) == 2
    for name, digest in original.items():
        assert hashlib.sha256((archived / name).read_bytes()).hexdigest() == digest
    print("metered denial, archive verification and keep passed", flush=True)
    policy.update(retention="delay", delayHours=1)
    api("v2/cameras/" + cam, {"mobile": policy}, "PATCH")
    time.sleep(4)
    assert len(files()) == 2
    policy.update(retention="delete", delayHours=0)
    api("v2/cameras/" + cam, {"mobile": policy}, "PATCH")
    wait(lambda: not files(), "acknowledged retention")
    stop(device)
    wait(lambda: not connected(), "device offline")
    tl = api(f"v2/cameras/{cam}/timeline?from={now-300000}&to={now+10000}")
    assert len(tl["spans"]) == 2 and not tl["pending"]
    assert all(p.get("location") == "archive" for p in tl["spans"])
    print("retention and offline archive timeline passed")


if __name__ == "__main__":
    source = "rtsp://127.0.0.1:39093/fixture"
    root = Path(tempfile.mkdtemp(prefix="mobile-test-"))
    try:
        run()
    finally:
        for process in reversed(processes):
            stop(process)
        shutil.rmtree(root)
