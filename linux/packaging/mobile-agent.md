# Sentinel passive mobile agent — candidate package

This archive contains the passive agent, not a second Sentinel VMS. It never
starts MediaMTX or changes recording files, camera configuration or retention.
It requires a Linux appliance with an existing external fMP4 recorder, a
private existing state directory (0700), and a separately configured Sentinel
all-role server. Network policy uses iproute2, NetworkManager and, for tailnet
routes, Tailscale. Keep retention only. Do not stop or replace an existing
uploader. This is preparation, not authorization to install.

## Verify on an isolated machine

Extract the archive into a new directory, run `sha256sum -c SHA256SUMS`,
`file sentinel-mobile-agent`, `ldd sentinel-mobile-agent` and
`./sentinel-mobile-agent -version`. The Linux agent may require the host
glibc loader/libraries even with CGO_ENABLED=0. Check on the actual target
architecture before starting the process. No system changes are needed for
these checks. The version command does not enroll or start services.

## Site configuration requirements (not an installation command)

- Existing source directory with readable completed MP4 files and corresponding
  .mp4.complete markers. Legacy files without a marker are not automatically
  marked or imported. Their migration requires separate validation.
- Separate 0700 state directory; no symlinks or source/state overlap.
- Management control listener explicitly enabled on the central all-role server
  (`-control-listen`, `-control-hosts`), with reachable address matching its
  control certificate. Preserve existing server credentials and data.
- Explicit agent `-listen` bound to its own IP, and `-video-url` HTTPS origin
  with `-tls-cert` and `-tls-key`. Server must independently trust the
  certificate and have the approved video origin configured. No certificate
  verification bypass. HTTP video is allowed only for all-loopback tests.
- Optional `-live-hls` points to the existing loopback HTTP MediaMTX stream.
  Agent does not enable HLS, change upstream authentication or start a stream
  by itself. Confirm actual upstream configuration before enabling.
- Enrollment token must be stored in a private file, never a command-line
  literal. Once enrolled, protect the persisted identity and remove the
  disposable token file. Do not reuse an identity for a different source.
- Explicit approved unmetered connection UUIDs; actual tailnet and route
  switching tests are still required.

A site-specific service unit and enrollment instructions must be reviewed
against the actual device, storage permissions, certificate trust and
network configuration. Do not install or enable a service from this package
without owner approval. Rollback for a future approved trial must stop only
the passive agent, leaving the original recorder, uploader, archive and
source files untouched; preserve state for investigation.

## Central server packaging

The existing distroless nonroot server Dockerfile is unchanged and contains
all normal VMS dependencies. The new docker-compose.mobile-test.yml is a
separate, local-only startup check using bridge networking, a fresh named
volume and loopback-published HTTP/control ports. It is not a remote
enrollment test and is not a TrueNAS production compose specification.
Build the candidate with the existing scripts/build.sh (PLATFORMS=linux).
From dist/docker, use a unique Compose project and an explicit local image
tag, for example:

    export SENTINEL_TEST_IMAGE=sentinel-mobile-test:local
    docker build --platform linux/amd64 -t "$SENTINEL_TEST_IMAGE" .
    docker compose -p sentinel-mobile-package-check -f docker-compose.mobile-test.yml config
    docker compose -p sentinel-mobile-package-check -f docker-compose.mobile-test.yml up -d
    docker compose -p sentinel-mobile-package-check -f docker-compose.mobile-test.yml ps
    curl -f http://127.0.0.1:39090/api/v1/status
    docker compose -p sentinel-mobile-package-check -f docker-compose.mobile-test.yml down

Ensure this project name and ports are unused first. The named volume
persists after down; do not attach an existing installation's volume.
The build and startup check do not validate TrueNAS, real ARM64 execution,
remote HTTPS trust, migration or actual network switching.
