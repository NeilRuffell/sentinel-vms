"""Disposable real-process passive mobile agent smoke test.

Requires built sentinel, sentinel-mobile-agent and ffmpeg (with libx264).
The source writer creates real encoded fMP4 and the existing .complete marker.
Optional --archive uses one all-role server and its local archive, requires
MediaMTX and iproute2, and simulates NetworkManager only inside the agent.
Optional --interrupt additionally stages a multipart recording and restarts
both processes, forcibly killing the sender. --live starts an additional
isolated MediaMTX with a synthetic RTSP publisher for real HLS decoding.
No production paths or camera connections.
"""
import argparse
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
from urllib.error import HTTPError, URLError
from urllib.parse import urljoin, urlsplit
from urllib.request import Request, urlopen

HOST = "http://127.0.0.1:39090"
CONTROL = "https://127.0.0.1:39091"
VIDEO = "http://127.0.0.1:39092"
processes = []
token = ""


def start(name, *args, **overrides):
    env = {k: v for k, v in os.environ.items() if not k.startswith("SENTINEL_")}
    # Do not inherit a proxy for the isolated local connection.
    env["NO_PROXY"] = env["no_proxy"] = "127.0.0.1,localhost"
    env.update(overrides)
    with (root / (name + ".log")).open("ab") as log:
        p = subprocess.Popen(args, env=env, stdout=log, stderr=log)
    processes.append(p)
    return p


def stop(p):
    if p.poll() is None:
        p.terminate()
        try:
            p.wait(timeout=15)
        except subprocess.TimeoutExpired:
            p.kill()
            p.wait()


def wait(check, label, timeout=90):
    until = time.monotonic() + timeout
    last_error = None
    while time.monotonic() < until:
        try:
            value = check()
            if value:
                return value
        except HTTPError as e:
            # Never include the URL: it may contain a video token.
            last_error = f"HTTP {e.code}"
            e.close()
        except (URLError, sqlite3.OperationalError, TimeoutError) as e:
            last_error = type(e).__name__
        time.sleep(0.25)
    suffix = f" (last error: {last_error})" if last_error else ""
    raise RuntimeError("timeout: " + label + suffix)


def api(path, body=None, method=None):
    req = Request(HOST + "/api/" + path,
                  None if body is None else json.dumps(body).encode(),
                  {"Content-Type": "application/json", "Authorization": "Bearer " + token}, method=method)
    with urlopen(req, timeout=10) as response:
        return json.loads(response.read() or "{}")


def management():
    p = start("server", "sentinel", "-role", "all" if archive_mode else "management", "-data", str(root / "ms"),
              "-listen", "127.0.0.1:39090", "-control-listen", "127.0.0.1:39091",
              "-control-hosts", "127.0.0.1", "-webrtc-port", "0",
              SENTINEL_MEDIAMTX_PORTS="39100,39101,39102,39103")
    def ready():
        if p.poll() is not None:
            raise RuntimeError("management process exited")
        return api("v1/status")
    wait(ready, "management startup")
    return p


def agent(*args):
    return start("agent", "sentinel-mobile-agent", "-data", str(root / "agent"),
                 "-source", str(root / "source"), "-listen", "127.0.0.1:39092",
                 "-management", CONTROL, "-video-url", VIDEO,
                 *(["-live-hls", "http://127.0.0.1:39111/dashcam"] if live_mode else []), *args,
                 PATH=str(root / "agent-tools") + os.pathsep + os.environ["PATH"] if archive_mode else os.environ["PATH"])


def footage(at, large=False):
    name = at.strftime("%Y-%m-%d_%H-%M-%S-%f_Z.mp4")
    canonical = at.strftime("%Y%m%d-%H%M%S-%f") + "000Z.mp4"
    p = root / "source" / name
    subprocess.run(["ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi",
                    "-i", "testsrc2=size=1280x720:rate=30" if large else "testsrc2=size=160x90:rate=10",
                    "-t", "12" if large else "4", "-an",
                    "-c:v", "libx264", "-g", "30" if large else "10", "-bf", "0", "-sc_threshold", "0",
                    *(["-preset", "ultrafast", "-crf", "10"] if large else []),
                    "-movflags", "+frag_keyframe+empty_moov+default_base_moof",
                    "-f", "mp4", str(p)], check=True, timeout=30)
    if large:
        assert p.stat().st_size > 3 * (1 << 20), "multipart fixture too small"
    return p, canonical, hashlib.sha256(p.read_bytes()).hexdigest()


def marker(p):
    p.with_name(p.name + ".complete").touch()


def count(camera):
    with sqlite3.connect(root / "ms" / "sentinel.db") as db:
        return db.execute("SELECT count(*) FROM mobile_segments WHERE camera_id=?",
                          (camera,)).fetchone()[0]


def fetch(url):
    u = urljoin(HOST + "/", url)
    assert urlsplit(u).netloc == urlsplit(HOST).netloc, "unexpected media origin"
    with urlopen(u, timeout=20) as response:
        return response.read()


def verify_playback(camera, recordings, window):
    t = api(f"v2/cameras/{camera}/video-token", {"rights": ["playback"]})
    prefix = t["gatewayUrl"]
    for p, name, digest in recordings:
        raw = fetch(prefix + f"/recordings/{camera}/{name}")
        assert hashlib.sha256(raw).hexdigest() == digest, "wrong original bytes"
        assert hashlib.sha256(p.read_bytes()).hexdigest() == digest, "source changed"
    playlist = fetch(prefix + f"/api/v1/cameras/{camera}/playback.m3u8?" + window).decode()
    assert "#EXTM3U" in playlist and "#EXT-X-ENDLIST" in playlist
    # Decode actual native init + pieces for every run, not just HTTP status.
    run = bytearray()
    decoded = 0

    def decode(data):
        output = root / "native-playback.mp4"
        output.write_bytes(data)
        subprocess.run(["ffmpeg", "-nostdin", "-v", "error", "-xerror", "-i",
                        str(output), "-f", "null", "-"], check=True, timeout=30)

    for line in playlist.splitlines():
        if line.startswith("#EXT-X-MAP:"):
            if run:
                decode(run)
                decoded += 1
            run = bytearray(fetch(re.search(r'URI="([^"]+)"', line).group(1)))
        elif line and not line.startswith("#"):
            run.extend(fetch(line))
    if run:
        decode(run)
        decoded += 1
    assert decoded >= len(recordings), "missing playback runs"
    try:
        fetch("/v/invalid" + f"/recordings/{camera}/{recordings[0][1]}")
    except HTTPError as e:
        assert e.code in (401, 403, 404), e.code
    else:
        raise AssertionError("invalid video token accepted")
    print("Native gateway playback decoded; originals identical; invalid token rejected", flush=True)


def verify_live(camera):
    config = root / "external-mediamtx.yml"
    config.write_text("""logLevel: info
rtspAddress: 127.0.0.1:39110
rtspTransports: [tcp]
rtmp: no
hlsAddress: 127.0.0.1:39111
hlsVariant: lowLatency
hlsSegmentDuration: 1s
hlsPartDuration: 200ms
webrtc: no
srt: no
paths:
  dashcam:
    source: publisher
""")
    mtx = start("external-mediamtx", "mediamtx", str(config))

    def listening():
        if mtx.poll() is not None:
            raise RuntimeError("external MediaMTX exited")
        try:
            with socket.create_connection(("127.0.0.1", 39110), timeout=1):
                return True
        except OSError:
            return False

    wait(listening, "external MediaMTX listener")
    publisher = start("external-publisher", "ffmpeg", "-nostdin", "-v", "error", "-re",
                      "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=10",
                      "-an", "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
                      "-g", "10", "-bf", "0", "-sc_threshold", "0", "-rtsp_transport", "tcp",
                      "-f", "rtsp", "rtsp://127.0.0.1:39110/dashcam")
    try:
        live = api(f"v2/cameras/{camera}/video-token", {"rights": ["live"]})["gatewayUrl"]
        master = live + f"/live/{camera}/index.m3u8"

        def playlist():
            if publisher.poll() is not None:
                raise RuntimeError("synthetic RTSP publisher exited")
            p = fetch(master).decode()
            assert p.startswith("#EXTM3U")
            return p

        p = wait(playlist, "authenticated HLS playlist", timeout=90)
        variant = next(l for l in p.splitlines() if l and not l.startswith("#"))
        media_url = urljoin(master, variant)

        def media():
            p = fetch(media_url).decode()
            init = re.search(r'#EXT-X-MAP:URI="([^"]+)"', p)
            segments = [l for l in p.splitlines() if l and not l.startswith("#")]
            if init and segments:
                return init.group(1), segments[-1]

        init, segment = wait(media, "complete LL-HLS segment", timeout=90)
        data = fetch(urljoin(media_url, init)) + fetch(urljoin(media_url, segment))
        out = root / "live-decode.mp4"
        out.write_bytes(data)
        subprocess.run(["ffmpeg", "-nostdin", "-v", "error", "-xerror", "-i", str(out),
                        "-map", "0:v:0", "-f", "null", "-"], check=True, timeout=30)
        playback = api(f"v2/cameras/{camera}/video-token", {"rights": ["playback"]})["gatewayUrl"]
        try:
            fetch(playback + f"/live/{camera}/index.m3u8")
        except HTTPError as e:
            assert e.code == 403, e.code
        else:
            raise AssertionError("playback token allowed live read")
        print("Real external MediaMTX LL-HLS decoded through agent; playback-only token denied", flush=True)
    finally:
        stop(publisher)
        stop(mtx)


def run():
    global token
    ports = (39090, 39091, 39092) + ((39100, 39101, 39102, 39103) if archive_mode else ())
    if live_mode:
        ports += (39110, 39111)
    for port in ports:
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", port))
    for name in ("source", "agent"):
        (root / name).mkdir(mode=0o700)
    if archive_mode:
        tools = root / "agent-tools"
        tools.mkdir(mode=0o700)
        (tools / "metered").write_text("yes\n")
        nm = tools / "nmcli"
        nm.write_text('#!/bin/sh\nprintf "ethernet\\n84c49eb4-7813-4b43-a908-e5643d83ba29\\n"\ncat "$(dirname "$0")/metered"\n')
        nm.chmod(0o700)
    ms = management()
    auth = {"name": "testowner", "password": secrets.token_urlsafe(24)}
    api("v1/setup", auth)
    token = api("v2/auth/token", dict(auth, grantType="password"))["accessToken"]
    enrollment = api("v2/recording-servers/enrollment-tokens", {"name": "passive"})
    tokenfile = root / "enroll-token"
    with os.fdopen(os.open(tokenfile, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as f:
        f.write(enrollment["token"])
    device = agent("-enroll-file", str(tokenfile))

    def connected():
        return [s for s in api("v2/recording-servers")["items"]
                if s["online"] and s["capabilities"].get("onboard")]

    rs = wait(connected, "passive enrollment")[0]
    tokenfile.unlink()
    camera = api("v2/cameras", {"name": "External synthetic", "mobile": {},
                                "rtspUrl": "rtsp://127.0.0.1:39093/unused",
                                "recorderId": rs["id"]})["id"]
    if live_mode:
        verify_live(camera)
    base = dt.datetime.now(dt.timezone.utc) - dt.timedelta(minutes=2)
    first = footage(base)
    time.sleep(3)
    assert count(camera) == 0, "unmarked file registered"
    marker(first[0])
    wait(lambda: count(camera) == 1, "completed marker registered")
    print("Actual mTLS enrollment and marker registration passed", flush=True)

    window = f"from={int((base.timestamp()-5)*1000)}&to={int((base.timestamp()+60)*1000)}"
    verify_playback(camera, [first], window)

    stop(ms)
    second = footage(base + dt.timedelta(seconds=20))
    marker(second[0])
    # Wait for the real agent's offline durable registration before restart.
    def queued():
        with sqlite3.connect(root / "agent" / "recorder.db") as db:
            return db.execute("SELECT count(*) FROM outbox WHERE id LIKE 'mobile:%'").fetchone()[0]
    wait(queued, "offline durable outbox")
    stop(device)
    device = agent()
    ms = management()
    token = api("v2/auth/token", dict(auth, grantType="password"))["accessToken"]
    wait(connected, "agent restart and reconnect")
    wait(lambda: count(camera) == 2, "offline replay")
    verify_playback(camera, [first, second], window)
    time.sleep(2)
    assert count(camera) == 2, "duplicate inventory"
    for p, _, digest in (first, second):
        assert hashlib.sha256(p.read_bytes()).hexdigest() == digest
        assert p.with_name(p.name + ".complete").is_file()
    assert len(list((root / "source").iterdir())) == 4, "source tree modified"
    print("Offline replay, restart, deduplication and source preservation passed", flush=True)
    if archive_mode:
        verify_archive(camera, [first, second], window, device, connected, ms, auth, base)


def verify_archive(camera, recordings, window, device, connected, ms, auth, base):
    network = "84c49eb4-7813-4b43-a908-e5643d83ba29"
    policy = {"automaticArchive": True, "archiveRecorderId": "local",
              "approvedNetworks": [network], "retention": "keep"}
    api("v2/cameras/" + camera, {"mobile": policy}, "PATCH")

    def attempted():
        with sqlite3.connect(root / "agent" / "recorder.db") as db:
            return db.execute("SELECT count(*) FROM onboard_files WHERE last_attempt>0").fetchone()[0]

    def committed():
        with sqlite3.connect(root / "ms" / "sentinel.db") as db:
            return db.execute("SELECT count(*) FROM mobile_segments WHERE camera_id=? AND archive_recorder_id='local' AND committed_at IS NOT NULL",
                              (camera,)).fetchone()[0]

    archive = root / "ms" / "recordings" / camera
    wait(attempted, "metered archive attempt")
    time.sleep(4)
    assert committed() == 0, "metered upload committed"
    assert not archive.exists() or not list(archive.iterdir()), "metered upload reached archive"
    print("Simulated metered network denied before staging", flush=True)

    (root / "agent-tools" / "metered").write_text("no\n")
    wait(lambda: committed() == len(recordings), "verified local archive", timeout=120)

    def acknowledged():
        with sqlite3.connect(root / "agent" / "recorder.db") as db:
            return db.execute("SELECT count(*) FROM onboard_files WHERE committed>0").fetchone()[0]

    wait(lambda: acknowledged() == len(recordings), "durable agent acknowledgment")
    for p, name, digest in recordings:
        assert hashlib.sha256((archive / name).read_bytes()).hexdigest() == digest
        assert hashlib.sha256(p.read_bytes()).hexdigest() == digest
        assert p.with_name(p.name + ".complete").is_file()
    assert not list(archive.glob(".*.part")), "staging file remains"
    print("Actual mTLS archive, local publication, matching hashes and keep policy passed", flush=True)

    if interrupt_mode:
        device, third = verify_interruption(camera, archive, device, ms, auth, base, connected)
        recordings.append(third)
    stop(device)
    wait(lambda: not connected(), "agent disconnected")
    verify_playback(camera, recordings, window)
    timeline = api(f"v2/cameras/{camera}/timeline?" + window)
    assert len(timeline["spans"]) >= len(recordings) and not timeline["pending"], timeline
    # Location describes inventory, not the current transport. Keep policy
    # retained both copies; disconnect must not erase last-known onboard
    # inventory. The playback above succeeds with the agent stopped, proving
    # that the archive is independently accessible.
    assert all(s["location"] == "both" for s in timeline["spans"]), timeline
    with sqlite3.connect(root / "ms" / "sentinel.db") as db:
        retained = db.execute(
            "SELECT count(*) FROM mobile_segments WHERE camera_id=? AND onboard=1 AND missing=0 AND archive_recorder_id='local' AND committed_at IS NOT NULL",
            (camera,)).fetchone()[0]
    assert retained == len(recordings), "disconnect changed last-known inventory"
    assert len(list((root / "source").iterdir())) == 2 * len(recordings)
    print("Offline archive playback and retained two-location inventory passed", flush=True)


def verify_interruption(camera, archive, device, ms, auth, base, connected):
    """Crash the sender with a real staged chunk, then restart both processes."""
    global token
    chunk = 1 << 20  # link.MobileChunk
    tools = root / "agent-tools"
    limit = tools / "stage-limit"
    # The test-only nmcli command denies new uploads once the receiver has
    # staged the specified number of bytes. This avoids timing a fast loopback
    # transfer by sleep or racing the archive worker. No application hooks.
    nm = tools / "nmcli"
    nm.write_text("""#!/usr/bin/env python3
from pathlib import Path
tools = Path(__file__).resolve().parent
limit = int((tools / "stage-limit").read_text())
parts = list((tools.parent / "ms" / "recordings").glob("*/.*.part"))
blocked = any(p.stat().st_size >= limit for p in parts if p.exists())
print("ethernet\\n84c49eb4-7813-4b43-a908-e5643d83ba29")
print("yes" if blocked else "no")
""")
    nm.chmod(0o700)
    limit.write_text(str(chunk))
    third = footage(base + dt.timedelta(seconds=40), large=True)
    source, name, digest = third
    marker(source)
    wait(lambda: count(camera) == 3, "multipart registration")

    def staged(n):
        files = list(archive.glob(".*.part"))
        if len(files) != 1:
            return False
        p = files[0]
        if p.stat().st_size != n:
            return False
        assert not (archive / name).exists(), "partial recording published"
        return p

    part = wait(lambda: staged(chunk), "first staged chunk", timeout=120)
    time.sleep(2)
    assert part.stat().st_size == chunk
    with source.open("rb") as f:
        assert part.read_bytes() == f.read(chunk)
    with sqlite3.connect(root / "ms" / "sentinel.db") as db:
        assert db.execute("SELECT committed_at FROM mobile_segments WHERE camera_id=? AND name=?",
                          (camera, name)).fetchone() == (None,)
    with sqlite3.connect(root / "agent" / "recorder.db") as db:
        assert db.execute("SELECT committed FROM onboard_files WHERE camera=? AND name=?",
                          (camera, name)).fetchone() == (0,)
    inode = part.stat().st_ino
    device.kill()
    device.wait(timeout=15)
    stop(ms)
    assert part.stat().st_size == chunk and part.stat().st_ino == inode
    print("Agent SIGKILL and server restart: uncommitted first chunk retained", flush=True)

    limit.write_text(str(2 * chunk))
    ms = management()
    token = api("v2/auth/token", dict(auth, grantType="password"))["accessToken"]
    device = agent()
    wait(connected, "multipart agent reconnect")
    wait(lambda: staged(2 * chunk), "second staged chunk after restart", timeout=120)
    assert part.stat().st_ino == inode, "stage replaced instead of resumed"
    with source.open("rb") as f:
        assert part.read_bytes() == f.read(2 * chunk)
    time.sleep(2)
    assert part.stat().st_size == 2 * chunk
    print("Existing staging file resumed to 2 MiB; prefix bytes identical", flush=True)

    limit.write_text(str(source.stat().st_size + 1))

    def acknowledged():
        with sqlite3.connect(root / "agent" / "recorder.db") as db:
            return db.execute("SELECT committed>0 FROM onboard_files WHERE camera=? AND name=?",
                              (camera, name)).fetchone() == (1,)

    wait(acknowledged, "multipart durable commit", timeout=180)
    assert not part.exists(), "completed stage not cleaned"
    assert hashlib.sha256((archive / name).read_bytes()).hexdigest() == digest
    assert hashlib.sha256(source.read_bytes()).hexdigest() == digest
    assert source.with_name(source.name + ".complete").is_file()
    with sqlite3.connect(root / "ms" / "sentinel.db") as db:
        assert db.execute("SELECT count(*) FROM mobile_segments WHERE camera_id=? AND name=? AND archive_recorder_id='local' AND committed_at IS NOT NULL",
                          (camera, name)).fetchone() == (1,)
    print("Interrupted multipart transfer committed exactly one verified archive", flush=True)
    return device, third


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--archive", action="store_true", help="also test local archive and metered policy")
    parser.add_argument("--interrupt", action="store_true", help="also crash/restart during multipart archive")
    parser.add_argument("--live", action="store_true", help="exercise actual isolated MediaMTX HLS through the agent")
    args = parser.parse_args()
    live_mode = args.live
    interrupt_mode = args.interrupt
    archive_mode = args.archive or interrupt_mode
    required = ("sentinel", "sentinel-mobile-agent", "ffmpeg") + (("mediamtx",) if archive_mode or live_mode else ()) + (("ip",) if archive_mode else ())
    for command in required:
        if not shutil.which(command):
            sys.exit("Missing executable: " + command)
    root = Path(tempfile.mkdtemp(prefix="sentinel-passive-e2e-"))
    ok = False
    try:
        run()
        ok = True
        print("PASS: passive process-level smoke test", flush=True)
    finally:
        for p in reversed(processes):
            stop(p)
        if ok:
            shutil.rmtree(root)
        else:
            print("Failure diagnostics retained in " + str(root), file=sys.stderr)
