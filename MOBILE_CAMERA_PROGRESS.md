# Mobile Camera development notes

Baseline 3ebfa7f, branch feature/mobile-camera. Apache-2.0. No production deployment.

## Source map and decisions

* CamerasSection.CameraEditor and KindPicker submit v2_cameras.go fields. cameras.go builds recorder configurations from store/models.go. Use the real enrolled recorder as owner. Never synthesize an ID or reuse the paid phone push API in v2_phone_cameras.go.
* Prefer the existing recording role. cmd/sentinel/controllink.go and link/remote/recording.go already enroll, renew and replay persisted snapshots on restart. Scope the device before applying a snapshot. link/recording.go resolves recording mode. MediaMTX writes local fMP4. Ordinary recorder/recordctl.go lists files for age and pressure deletion in retention.go. Keep explicit UTC onboard names outside that destructive list.
* playback/library.go and plan.go index local files and plan fragments. recorder/recordings.go, recorder/playback.go and videogw validate read paths. server/playback.go playbackRecorder selects one recorder for a range. Mixed playback requires per-piece routing and persisted inventory, independent of the control link. Keep bookmark, event and evidence associations on camera and time (store/bookmarks.go and server/bookmarks.go).
* v2_uploads.go and store/uploads.go stage evidence parts. recorder/import_mac.go verifies evidence imports. Ordinary archive needs its own authenticated commit and recovery semantics before device deletion can be enabled.
* Add independent availability to operator/TimelineBar, timelineMath and shared/Timeline, preserving the viewer/usePlaybackEngine wall clock. Do not infer availability from quality or edge flags. Generate types from api/openapi.yaml when the HTTP contract changes.

## Draft review status

Implementation b028ce1 follows the planning commit be21e63. **Blocked for merge and deployment.** The matrix below retains the original gates. A partial result means the stated checks passed and the rest of the gate is NOT RUN. No partial result counts as a pass.

## Follow-up review and test candidate

* Network policy commits d5eb983 and 118b465: recognize a Tailscale peer routed through tailscale0; require every potentially usable physical link to be explicitly approved and unmetered. Ambiguous links (including active USB gadget connections) block uploads. Polling is not a kernel egress guard. No real Tailscale or hardware test yet. The two published files match the isolated Go 1.23.2 harness source blobs; 29 policy/monitor cases passed with race instrumentation, using simulated OS queries and a BindToDevice compatibility shim. Full Go 1.27.1 build and e2e were not rerun.
* Resume-offset hardening through 3097eb0: sync the staging file and camera/recordings directories before acknowledging a partial offset, including retry probes. The sync helper and four success/error tests passed three race-enabled repetitions on disposable Linux files with Go 1.23.2. The published helper/test blobs match the independently executed sources. Full recorder integration, real power-loss, and TrueNAS storage durability tests are not run.
* Initial testing must use an isolated host, synthetic footage and new data directories. On hardware, leave archive retention at keep, and initially disable automatic archive until playback is verified. Do not migrate production data or replace the existing Pi uploader. The known deletion-ledger crash window, staging quotas, long mixed-source jobs and original acceptance failures remain open. No acceptance gate is promoted to PASS by these isolated tests.

## Owner clarification and passive agent correction

The existing managed onboard mode starts Sentinel's MediaMTX supervisor. This conflicts with the owner's clarified requirement: the Pi remains an externally managed MediaMTX recorder, with only a passive integration agent; TrueNAS hosts the sole Sentinel VMS. No source recordings or running systems have been modified.

Implemented in this correction:
* Managed onboard startup restricted to explicit loopback test fixtures; normal recording/management roles unchanged. The synthetic e2e fixture opts in explicitly.
* `playback.ExternalCaptureName` converts supported native-format filenames into canonical UTC protocol names without renaming the source. It requires explicit timezone for zone-less names, refuses repeated/skipped local times, invalid dates and unsupported precision.
* Independent isolated Go 1.23.2 tests: 12 fixture guard cases and 20 name conversion cases, three repetitions with race detection, all passed; go vet passed. Published helper/test blob hashes matched the locally tested files. Tests used the existing ParseName implementation extracted from the repository. Full Go 1.27.1 repository build and integrated startup were not run.
* The passive agent entrypoint, safe source descriptor/ledger binding, close notification/recovery, existing-media token serving, archive keep transfer and external-agent end-to-end tests still need implementation. No hardware deployment is authorized. The previous acceptance matrix is historical evidence for the managed fixture, not acceptance of the passive agent.

## Actual Pi source compatibility

The owner supplied the current MediaMTX configuration: flat per-stream directory `/media/pi/07F4-235E/recordings/dashcam/`, fMP4, 1s parts, 60s segments, no MediaMTX automatic deletion, recordPath `%Y-%m-%d_%H-%M-%S-%f_%z`, completion hook `touch -- "$MTX_SEGMENT_PATH.complete"`. Actual observed basename `2026-12-12_01-54-10-703177_Z.mp4` maps to canonical protocol metadata `20261212-015410-703177000Z.mp4` without changing the disk name. Offset-bearing names are parsed directly without using the host timezone. The Pi reports Europe/London, synchronized clock. Actual marker presence and FAT filesystem behavior are not yet validated. Existing uploader is still independent and can remove recordings; never assume a marker guarantees indefinite availability.

* `ExternalCaptureName` now accepts this exact external pattern and explicit numeric offsets, with 31 total timestamp cases.
* `OpenExternalRecording` opens a basename and regular completion marker read-only relative to an already-open trusted local source directory on Linux; no basename symlinks or FIFO blocking. It rejects empty, oversized or newer-than-marker footage. Recheck detects ordinary modifications, removal and replacement after index/hash. The 13 filesystem tests use disposable fixtures, not real camera video. Media validation, durable inventory binding, watcher, tokenized playback and transfer orchestration remain unwired.
* The Tailscale route classifier now ignores an explicitly DOWN, NO-CARRIER Ethernet link with no LOWER_UP flag even when it retains an address. This matches the supplied USB Gadget diagnostics. Return of carrier requires normal approval; 6 additional simulated cases. No kernel-level egress guarantee; real network transition testing outstanding.
* Independent Linux AMD64 Go 1.23.2 runs: 31 timestamp + 13 filesystem + 8 original uplink + 25 route + 2 monitor cases, three repetitions, race detection and go vet passed. Network tests use the existing BindToDevice shim, not actual socket binding. All six updated/new source blob hashes match independently tested files. An intermediate filename-regex publication error was caught by hash comparison and corrected at c4fe1b2 before continuing. Full Go 1.27.1 integration, ARM64 and CI are not verified. No acceptance gate promoted; no production changes.

## Passive agent integration candidate

A separate Linux command, `cmd/sentinel-mobile-agent`, now uses the existing enrolled remote client, recorder SQLite/outbox, scoped video-token gateway, native fMP4 indexing/cutting, and authenticated archive chunk protocol. It does not invoke the management entrypoint, MediaMTX supervisor, ordinary recorder configuration, detection, or recording retention. It accepts locally configured source and private state directories only, binds that source to one enrolled identity and camera, discovers the existing .complete markers via inotify with bounded startup/reconnect/periodic scans, and keeps source basenames mapped to immutable canonical names in the agent database. It exposes raw media, init and pieces through the native gateway, with no unprotected video listener. Archive is keep-only; no source deletion path. Remote video requires a trusted HTTPS origin configured on both sides; HTTP permitted for explicit loopback fixtures only.

New repository integration test covers completed vs unclosed/invalid synthetic footage, offline outbox/restart, idempotent registration, native token-scoped playback, resumed keep-only transfer, changed-file refusal, camera-binding rejection and original-byte preservation. **NOT RUN** against the full repository; this environment cannot obtain the full source checkout/toolchain/dependencies. Independent helper checks (8 path cases, 12 marker parser cases, 1 digest test containing success, cancellation and truncated read assertions) passed three race-enabled repetitions under Go 1.23.2; go vet passed. The helper and helper-test blob hashes matched the locally executed files. Actual inotify integration, SQLite-backed agent test, full build, real fMP4 playback throughput, trusted TLS deployment, and FAT32 behavior still require validation. The agent hashes the whole file per playback request for this correctness-first candidate, so real-time performance is unverified. Live viewing from the existing MediaMTX origin is not wired; no readiness claim. Central mixed-source exports, deletion/crash recovery and remaining acceptance gates remain open. No production deployment. The existing uploader remains untouched and may remove files.

The Linux CI workflow now cross-compiles the agent and, after successful tests, uploads the AMD64/ARM64 server and agent binaries with SHA256SUMS on the feature branch. It does not publish a release or Docker image. CI execution still requires verification; no installable artifact is claimed.

## Owner local build: Go 1.27.1, Linux AMD64

The owner ran the targeted tests at 3147509. Dependencies downloaded and all three selected packages compiled. Network classifier/monitor, archive stage sync, mobile UTC playback, external completed-file access and passive local helpers passed. Passive integration stopped at its data-directory privacy guard (temporary test directory permissions); external-name tests failed three Vancouver expectations because updated tzdata implements BC's permanent UTC-7 after March 2026. Neither vet nor agent cross-compilation ran because the shell stopped on test failure.

Fixture-only fixes f0f6b8f and f28d7974: historical 2025 DST cases preserve ambiguity/nonexistent-time coverage across tzdata versions; the integration test explicitly chmods its disposable state directory to 0700. Runtime security and timestamp parser are unchanged. Independent extracted playback test harness (Go 1.23.2) passed three race-enabled repetitions plus vet; the corrected timezone-test blob matches the tested file. Full integration rerun on the owner's Go 1.27.1 machine is required. No acceptance gate promoted, no production changes.

## Owner local retest: e24e127

The owner supplied complete terminal output for Go 1.27.1 on Linux AMD64. The targeted `go test -v -race -count=1 -timeout 15m -run 'TestPassive|TestExternal|TestMobile' ./internal/recorder ./internal/playback ./internal/link/remote` passed all selected tests in all three packages (recorder 1.274s, playback 1.027s, remote 3.129s). The passive SQLite inventory/playback/keep integration test passed (0.18s) with synthetic media and a fake archive sink. Both prior fixture failures are resolved. `go vet ./cmd/sentinel-mobile-agent ./internal/recorder` completed successfully. CGO_ENABLED=0 Linux AMD64 and ARM64 agent builds succeeded; both ELF files are dynamically linked. Owner-reported SHA-256:
- AMD64: 214027318c01df0883de2c26e870392e31a587784f3a496dded255d8bf62e3d7
- ARM64: 141f5412ae780a77495e706128eecd9b9c0586707c354f98ec7f7b6b5c6c393a

This is owner-executed full-repository targeted testing, not an independently executed full test suite or hardware acceptance result. No binary installation, real control-link end-to-end test of the passive agent, Pi runtime/ABI validation, dashboard build, or TrueNAS Docker verification yet. No production changes or acceptance gate promotion. Keep-only remains mandatory.

## Owner dashboard and full Linux regression run

Owner-provided terminal log: Node v24.19.0 / npm 11.17.0, official Node archive checksum matched; npm ci succeeded, production TypeScript/Vite build succeeded, 66/66 test files and 662/662 web tests passed. npm audit reported two moderate vulnerabilities; advisory details not supplied, no dependency changes made. Linux AMD64 Sentinel server compilation succeeded. Full go test -race -timeout 30m ./... completed successfully, including HomeKit, recorder, remote link, playback, server and store. The checkout used for the server build was not printed in this log; preceding owner test checkout was e24e127, and 0b4d53a was a documentation-only follow-up. These are owner-executed results, not tests independently executed by the assistant.

Next gate: new linux/e2e/passive_mobile.py process-level smoke test (5c4870c). It launches only disposable loopback management and passive-agent processes, generates real H.264 fMP4 via FFmpeg, tests the existing completion-marker convention, real enrolled control link, tokenized raw and native fragment playback with decoding, offline outbox/restart/replay and unchanged source hashes. It neither starts MediaMTX nor tests real archive transfer; it uses synthetic footage, not Pi video. This script has been authored and published but not executed. Requires locally built sentinel, sentinel-mobile-agent and ffmpeg with libx264, and free loopback ports 39090-39092. Failure logs retained in a disposable temporary directory. TrueNAS packaging, real archive transfer, hardware, external live view, and acceptance gates remain outstanding. No production changes.

## Owner passive process smoke test

The owner ran linux/e2e/passive_mobile.py at 9e8da85 using the previously built binaries. Reported PASS: actual mTLS enrollment, marker registration, native gateway playback decoded by FFmpeg before and after restart, invalid-token rejection, offline outbox replay, deduplication, and original source hashes/names preserved. This is real loopback process integration using synthetic fMP4, not Pi hardware acceptance. No production changes.

Next gate: optional --archive mode (07ff619) extends the same test to one all-role Sentinel server with its local archive destination, matching the intended single-server deployment. It starts a disposable server-side MediaMTX helper, simulates NetworkManager metering only in the agent process, and checks metered denial before staging, real mTLS upload, durable acknowledgment, archive/source SHA-256 equality, keep policy and decoded offline archive playback/timeline. Requires MediaMTX on PATH and iproute2. New mode is authored and published, not yet executed; actual physical network changes, interrupted multipart transfers, power loss, Docker packaging and hardware validation remain outstanding. The previous successful process test remains valid for the original test revision.

## Owner real local archive run (4645da4)

Owner reported successful actual loopback mTLS upload into the all-role server's local archive, with simulated NetworkManager metered denial before staging, durable receiver and agent commit records, matching archive/source SHA-256, retained originals and markers, and decoded native gateway playback after agent shutdown. The final assertion failed because the test expected location=archive despite keep retention. Both timeline spans correctly reported location=both with no pending spans. Specification section 3 requires retaining last-known onboard inventory on disconnect; section 6 prefers the archive when both copies exist. Location is inventory, not the active playback route. Test-only correction 2070590 asserts both and additionally checks retained onboard/nonmissing and committed local archive flags in management SQLite. No runtime change or test relaxation of byte integrity/offline access. Corrected full run not yet executed. UI wording does not explicitly distinguish stale onboard inventory in the both state; that remains a separate specification gap. Real Tailscale network transitions, multipart crash recovery, hardware, Docker packaging and long mixed-source exports are not accepted by this run. No production changes.

## Owner corrected archive acceptance run (f9e3712)

The owner reported PASS for the entire passive process-level smoke test with --archive, including the corrected retained two-location assertion. Real loopback mTLS transfer into local Sentinel archive, source/archive digest equality, simulated metered denial, durable commit records, offline native playback and inventory preservation are verified by that owner run. No production changes.

Added --interrupt mode at 280a4fc. It creates a third real encoded fMP4 larger than three 1 MiB chunks; a test-only nmcli shim checks staging size to stop at 1 MiB, verifies uncommitted state and prefix bytes, SIGKILLs the agent, stops/restarts the server and agent, permits 2 MiB total, checks same staging inode and exact prefix, then resumes to final verified commit and offline decoding. No runtime changes; tests use disposable paths only. Independently generated and decoded the same large fixture with local FFmpeg (21,163,522 bytes), and exercised the exact staging-limit shim logic with five threshold cases; all passed. Full new process test is not yet run. Server restart is orderly, not a power-loss simulation; physical Tailscale transitions, storage power-loss durability, live view, mixed long exports, Docker and hardware acceptance remain outstanding.

## Owner multipart crash-recovery run (7ecf657)

Owner reported full PASS for --interrupt. Actual staging file retained its inode and exact first 1 MiB prefix across agent SIGKILL and orderly all-role server shutdown/restart; resumed to 2 MiB, then exactly one durable verified archive, unchanged source and marker, and successful decoded offline playback. Network state was simulated inside the disposable process; no power-loss guarantee, receiver SIGKILL, lost-ACK injection or real Tailscale switch claimed. No production changes.

## Native mixed-source long export candidate

a3033aa + aba8b34 implement the mobile all-role job path by reusing the existing source-aware mobile read pipeline, native playback.LongExport keyframe chunks, masks/blur/watermark options, existing tasks, local recorder prepared download/evidence adoption, audit and scheduled job entrypoint. No new recorder service. Passive agent still refuses export commands. Known unavailable ranges rejected even with offline metadata display disabled; cancellation and native chunk deadlines propagated into network reads via context-aware library callback. The existing short export 4 GiB materialization ceiling is retained; long jobs use a 64 GiB total fetched-byte ceiling, existing disk preflight, per-fetch free-space reserve and 32 MiB response ceiling. This ceiling is a conservative implementation decision, not a guarantee that every 12-hour high-bitrate recording fits. All-role local recorder and management share the data directory; split management-only mixed/onboard jobs explicitly refuse, while existing archive-only separate recorder jobs remain supported. One mobile export at a time; abandoned long scratch cleaned on next long export. Job state remains in memory like existing long jobs (not restart-resumable). Full-resolution agent only; no mixed-quality guarantee.

Updated TestMobileArchivePlayback now verifies a >31-minute wall-clock selection with four real fMP4 runs across two sources and two native long chunks, verifies downloaded SHA-256 and decoded frame count, evidence adoption/hash and refusal when required onboard footage is offline. Sparse fixture is not a continuous 12-hour workload. New code and tests are authored and reviewed but not compiled or run in the full repository. Do not promote M17 until testing, including scheduled jobs, cancellation, masks and real longer-duration footage, succeeds. Previous full Go/web and process results apply to the earlier binaries, not this new server revision.

## Owner mixed-source long-export regression run (8261f51)

Owner supplied PASS for all 16 top-level selected server/playback/recorder tests, including updated TestMobileArchivePlayback (mixed download frame-count and SHA-256, evidence verify, unavailable refusal), existing job cancellation/options/disk checks, go vet and AMD64 server rebuild. Archive read samples connected 4.096574 ms, offline 4.06223 ms, stalled 4.013068 ms; single local observations, not production performance. Repeated earlier --interrupt also passed. M17 remains partial: continuous long footage, mobile-specific cancellation/masks/scheduled execution and real device performance not yet verified. Previous full-suite run predates new changes.

## Passive live HLS candidate

Optional locally supplied -live-hls config maps one existing loopback HTTP MediaMTX stream to the authenticated native /live routes. No continuous read, camera control, recording change or WebRTC signaling. Restricts origin and path, disables redirect/proxy, bounds response size/time/concurrency, rejects external/malformed playlist URIs, preserves session queries and uses existing token scope and Opus filtering. Readiness only reflects recent successful on-demand reads; idle cameras may report not ready. New fixture test checks token/assignment scope, no idle traffic, playlist and segment mapping, query preservation, no credential forwarding, redirect/external URI refusal. New code/test not compiled or run yet. Real MediaMTX LL-HLS and browser playback, physical Pi and TrueNAS container/TLS validation remain outstanding. No production changes.

Optional --live mode (a677ccb) adds a separate disposable MediaMTX process bound to loopback RTSP 39110/HLS 39111 with a synthetic FFmpeg publisher. It fetches native tokenized master/media/init/segment URLs and decodes the combined fragment, checking playback-only tokens cannot read live. No existing recorder is contacted. Authored, not executed; local environment has no repository network access or full Go 1.27.1 toolchain. Test uses a synthetic publisher only; HLS settings, upstream local auth, actual Pi and browser performance remain unverified.

## Owner live HLS integration run (765fb02)

Owner supplied successful targeted race-enabled recorder/server/playback tests, including TestPassiveLiveHLS, go vet and AMD64/ARM64 agent compilation. The real --interrupt --live process test timed out before obtaining the authenticated master playlist; subsequent archive/crash tests did not run. Inspection of the pinned MediaMTX v1.21.1 internal/servers/hls/http_server.go and session.go confirmed that initial index.m3u8 without cookieCheck=1 produces a 302, and without an upstream cookie the handshake uses the session query parameter. Passive agent correctly refuses redirects, but omitted this required handshake. New correction sets cookieCheck=1 only on the configured upstream index.m3u8 request, replaces duplicate caller values, preserves other parameters, rejects invalid query syntax, and retains all redirect, credential and destination restrictions. Mock upstream now reproduces the redirect and verifies session queries; E2E retry diagnostics retain the last HTTP status without logging token URLs. New changes are not yet compiled or executed; actual LL-HLS decode remains unverified. No production changes.

## Owner successful live and archive integration (1abb509)

Owner reported TestPassiveLiveHLS passed under race detection, both agent architectures compiled, and the complete --interrupt --live process test passed. Actual isolated MediaMTX LL-HLS decoded through the agent, playback-only token rejected; enrollment, native playback, offline replay, simulated metered denial, real verified archive transfer, SIGKILL sender recovery with orderly receiver restart, matching prefixes and final hashes, offline archive playback and retained originals all passed. Server binary was built at 8261f51; subsequent runtime changes concerned the passive agent. Real browser playback, remote TLS, Pi hardware and Tailscale physical transitions are not verified. No production changes.

## Packaging candidate

The existing Linux build script's October FFmpeg release returns 404 from the canonical upstream repository (renamed FFmpeg-Builds/FFmpeg-Builds). Re-pinned to dated 2026-12-13-12-49 FFmpeg 8.1.4 LGPL assets using upstream GitHub asset digests for both architectures. Cloudflared and ONNX Runtime existing pins independently matched published release asset metadata. No third-party binaries downloaded or tested here. Dated FFmpeg builds expire; preserve verified cache and recheck before later release builds. The existing full release/Docker context is retained, with separate passive-agent archives, SHA256SUMS and verification/installation prerequisites. Added separate loopback-only Compose startup fixture with all-role control listener explicitly enabled, isolated named volume and no production image/paths. Actual Docker build and test remain outstanding; owner laptop previously had no Docker. No changes to production compose or runtime Dockerfile. No production deployment or retention changes.

## Owner release packaging run (67d3b77)

Initial release build stopped on a curl TLS unexpected EOF during ARM64 downloads. Retried with bash -x and the same cache; owner supplied complete successful trace. Cached model, MediaMTX, cloudflared, FFmpeg and ONNX Runtime digests matched the pinned values for both architectures; the remaining ARM64 FFmpeg and ONNX Runtime downloads succeeded. Dashboard built; both release tarballs (232M amd64, 226M arm64) and separate passive agent tarballs (6.8M amd64, 6.2M arm64) created, with manifests and Docker context for both architectures. Agent manifest verification after extraction and actual packaged binary execution are still pending. Docker build/container startup, TrueNAS compatibility and real ARM64 execution remain outstanding. Earlier TLS error resolved on retry; exact network cause unknown. No runtime code or production changes.

## Owner packaged binary verification (67d3b77)

Owner reported both staged agent SHA256SUMS checks passed, file confirmed x86-64 and aarch64 ELF dynamically linked binaries, and packaged AMD64 server and agent printed version 0.0.0-67d3b77. ARM64 execution remains untested. Docker absent on laptop; owner requests container validation on TrueNAS instead. Preserve production container and data; isolated candidate first. No production changes performed.

## TrueNAS local source-build path (no CI)

Owner prefers a direct build from GitHub on TrueNAS because laptop is on a slow mobile connection. Added linux/packaging/Dockerfile.source: pinned Node 24.19.0 and Go 1.27.1 build stages, existing release script and checksum pins, BuildKit caches, scratch exporter containing the normal Docker context and standalone agent archives. Builds both Linux architectures like the already tested release script. No host compiler installation, GitHub Actions, registry publication or laptop upload needed. Existing runtime Dockerfile unchanged. New source-build wrapper not executed; exact builder image tag availability and TrueNAS BuildKit execution still require verification. Existing Sentinel replacement explicitly requested by owner for test environment; inspect deployment config and preserve rollback/data before replacement. No live container changed by this commit.

## Owner authorized TrueNAS replacement (67d3b77 runtime)

Owner explicitly authorized replacing the existing test installation. The locally built AMD64 Docker context was transferred over SSH and built successfully on TrueNAS 27.0.0-RC.1, Docker Engine 29.0.4, Compose 2.40.3, x86_64. Runtime image printed the expected 0.0.0-67d3b77 version. Owner stopped the old 3.6.1 container, completed a pre-upgrade backup command, retained the old stopped container and started the candidate with the existing writable data bind, host networking, nonroot UID/GID and restart policy. Owner reported dashboard and explicitly enabled LAN control listener both listening; the status API returned setupRequired=false and correct candidate version. Initial container health remained starting (no health probe yet). Existing camera/playback/browser behavior and backup restoration not yet verified. No Pi changes or enrollment yet. Local source-build Dockerfile from 62d9b81 was not used or validated. No upstream release or CI run. No site-specific addresses, hostnames, credentials or recording paths stored here.

## Implementation and test installation (synthetic fixture only)

Build the web assets and Linux binary with the pinned repository toolchain on an isolated build host or CI. The existing `linux/e2e/mobile.py` uses synthetic MediaMTX sources, disposable directories, loopback listeners, and the explicit managed-fixture opt-in. It is not a hardware installation procedure. Do not run a second recorder against the Pi stream, change existing MediaMTX or uploader configuration, enable deletion, or install the original managed mode on the Pi. The external-agent installation procedure is blocked until the implementation and independent tests pass.

## Compatibility, storage and rollback

* Schema 6 adds optional mobile settings, assignment constraints and mobile_segments to management. Empty settings preserve ordinary cameras. Recorder SQLite holds the onboard ledger, inventory revisions and outbox. Keep recorder state together with its media. Mixed-version mobile peers are unverified. Upgrade all test peers together.
* The camera UUID and recording owner stay fixed. The optional mobile API object augments the RTSP camera. The paid phone route is unchanged. OpenAPI and generated TypeScript accompany the server changes. Unknown-field behavior on old clients needs validation.
* Identity includes camera, UTC capture time, quality and SHA-256. The completion hook queues indexed metadata. Startup, reconnect and periodic recovery supplement the hook. Turning persistent metadata off hides unavailable onboard-only spans while preserving the ledger, annotations and media. Server archive expiration clears the archive location and blocks re-upload of that identity. A retained available onboard copy may still serve playback.
* A dedicated recording transfer uses the enrolled link and native recorder commands. Evidence uploads have different ownership and publication semantics. The receiver limits parts to 1 MiB and files to 32 GiB, checks a free-space reserve, stages privately and verifies structure, size and hash before publishing. The recorder checks the returned policy fingerprint and probes again before deletion. Power-loss durability, accumulated staging space and competing policy changes require fault tests.
* Before a test upgrade stop writers and snapshot all databases, media and configuration together. Management creates sentinel.db.bak-<version>-<UTC time> for migration. To roll back stop test services, preserve the new state separately, restore matching prior binaries, configuration, databases and storage into clean directories, then restart and check ordinary playback. Never combine old databases with newer WAL files. The automatic database backup alone cannot recover deleted media or post-upgrade changes. No production conversion or downgrade was attempted.

## Execution record

Commands run from linux unless specified. Results refer to the development stage indicated. Passing tests were not all repeated on the final commit.

* Baseline Go suite and build passed. Web baseline passed 660 tests. In web, npm ci, npm run gen:api, npm run test (662/662 across 66 files) and npm run build passed with the feature.
* Feature go test ./... failed on both full runs in internal/homekit TestResetPairings at homekit_test.go:564, started=1 stopped=1. Other packages reported no failures. go test ./internal/homekit -run TestResetPairings -count=5 passed in isolation. The cause remains unresolved.
* Targeted mobile policy, parsing, playback, network and store checks passed during implementation. go test -run 'TestMobile|TestOpensV0|TestFreshData' ./internal/server ./internal/recorder ./internal/store passed after schema changes. Early targeted race checks passed for server, recorder and playback. Store and remote had no matching race tests in that run.
* go test -race -v -run '^TestMobileArchivePlayback$' ./internal/server passed with the stalled device fixture. Single in-process reads under race instrumentation took 8.73 ms connected, 5.06 ms disconnected (archive-only baseline), 5.21 ms stalled. Zero device command/video calls for the stalled archive read and clip. These samples are not LAN benchmarks.
* python3 e2e/mobile.py passed with actual Sentinel processes, MediaMTX, FFmpeg, loopback mTLS and simulated network classifications. Latest publisher stop to inventory was 0.632 s. Both files decoded. Two unavailable spans, metered refusal, matching archive hashes, keep, a short pre-delay check, deletion and two offline archive spans passed.
* An overlapping build saw the policy fingerprint change mid-edit and failed compilation. Completed builds passed. go vet ./... passed before the final long-job guard. After that guard, go test -v -run 'TestMobileArchivePlayback|TestV2ExportJob|TestExportSched' ./internal/server passed the mobile test and three export job tests. No matching scheduler test ran.
* go build -o <temporary-output> ./cmd/sentinel passed. Final CGO_ENABLED=0 GOOS=linux GOARCH=<amd64 or arm64> go build -trimpath -o <temporary-output> ./cmd/sentinel passed for both architectures. git diff --cached --check passed for implementation. Full race suite, upstream CI, release packaging, macOS and iPhone testing were not run.

## Mandatory acceptance matrix

| ID | Result | Evidence and outstanding work |
|---|---|---|
| M01 | PASS | Server-rendered mobile-only controls, fixed/phone exclusions, defaults, API create/edit/read and assignment checks passed. Interactive browser walkthrough outstanding. |
| M02 | PARTIAL | Real enrollment, operator denial and foreign registration/upload rejection passed. Test revocation during use, renewal, stolen credentials and all media scopes. |
| M03 | PARTIAL | Restarted onboard without management and decoded both files. Physically isolate WAN and test long-duration recording and capacity exhaustion. |
| M04 | PARTIAL | Loopback registration timing above. Measure actual close to rendered timeline on healthy LAN and verify automatic refresh. |
| M05 | PARTIAL | Two files after restart and idempotent re-registration passed. Inject failed listings, stale revisions, missed hooks and large backlogs. Reconciliation stops above 50,000 active entries. |
| M06 | PARTIAL | Archive-off local recording, playback and preserved files passed. Instrument idle traffic and prolonged disabled operation. |
| M07 | PARTIAL | Wi-Fi/Ethernet allowlist, unknown, guessed, wrong profile, VPN, cellular and metered decisions tested. Switch real route and metering mid-part. |
| M08 | PARTIAL | Offset probe at 1,024 bytes and resume passed. Kill and restart each endpoint during transfer, including network interruption. |
| M09 | PARTIAL | Corrupt payload rejected and partial hidden. Exhaust quota/disk, inject sync errors, verify original survives. Aggregate staging quota and stale-part cleanup remain open. |
| M10 | PARTIAL | Repeated probe returned identical commit. Drop real ACK, race conflicting publication and crash between file, database and acknowledgment. |
| M11 | PARTIAL | Keep, no early deletion during brief observation and immediate verified deletion passed. Test actual delay expiry, restart, policy races, archive expiry and crash around unlink. |
| M12 | PARTIAL | Three spans, two discontinuities, init and media pieces in both directions passed. Exercise actual player gap seeking and continuous decoding across transitions. |
| M13 | PARTIAL | Offline labels, hash, stalled-source latency and archive-only export passed. Verify player seeks under real transport stalls and archive loss. |
| M14 | NOT RUN | Disconnect was tested between requests. Interrupt active playback, reconnect and check position, refresh and gap recovery. |
| M15 | PARTIAL | Archive preferred with device file removed. Exercise pre-commit cached URLs after handoff, automatic browser refresh, fallback on missing archive and cache invalidation. |
| M16 | PARTIAL | Bookmark camera and time survived handoff/disconnect. Verify event, ALPR, evidence and bookmark continuity across restarts and reconnect. No new onboard ALPR claimed. |
| M17 | FAIL | Mixed clip decoded, JPEG returned, evidence verified and unavailable range rejected. Long and scheduled jobs require one recorder and reject mixed ranges. Complete multi-recorder jobs and validate masks, audit and evidence across restart. |
| M18 | PARTIAL | UTC fractional forms, DST, misleading mtime, malformed names and duplicate replay checked. Exercise overlaps, conflicting timestamps, clock jumps and actual device filenames. |
| M19 | FAIL | Full Go suite failure above. Verify realistic populated v5 upgrade, rollback, legacy modes and clients. |
| M20 | PARTIAL | Foreign owner, invalid policy, traversal names, corrupt media and duplicate replay checked. Add adversarial metadata, symlinks, redaction, concurrency, exhaustion and revocation tests. |
| M21 | PARTIAL | Linux AMD64/ARM64 and web built. Official release bundle, upstream CI, Apple clients and physical ARM64 execution remain outstanding. |

Additional limitations include single-camera full-resolution onboard operation, generic pause reporting, unverified direct HTTPS deployment and limited inventory windows (10,000 entries or 64 MiB of index data). Validate real Pi completion hooks, storage health, low-resolution compatibility, operator failure messages and legacy footage migration in isolation before any rollout decision.

## Changed files

Implementation paths relative to the repository root, grouped by the existing package layout.

- linux/api/openapi.yaml
- linux/cmd/sentinel/main.go
- linux/e2e/mobile.py
- linux/internal/link/messages.go
- linux/internal/link/mobile.go
- linux/internal/link/remote/management.go
- linux/internal/link/remote/mobile.go
- linux/internal/link/remote/mobile_linux.go
- linux/internal/link/remote/mobile_linux_test.go
- linux/internal/link/remote/mobile_other.go
- linux/internal/link/remote/recording.go
- linux/internal/media/mediamtx.go
- linux/internal/playback/clip.go
- linux/internal/playback/fmp4.go
- linux/internal/playback/library.go
- linux/internal/playback/plan.go
- linux/internal/recorder/commands.go
- linux/internal/recorder/mobile.go
- linux/internal/recorder/mobile_archive.go
- linux/internal/recorder/mobile_test.go
- linux/internal/recorder/mobile_transfer.go
- linux/internal/recorder/playback.go
- linux/internal/recorder/recorder.go
- linux/internal/recorder/recordings.go
- linux/internal/recorder/retention.go
- linux/internal/recorder/store.go
- linux/internal/server/cameras.go
- linux/internal/server/export_jobs.go
- linux/internal/server/mobile.go
- linux/internal/server/mobile_archive.go
- linux/internal/server/mobile_archive_test.go
- linux/internal/server/mobile_export.go
- linux/internal/server/mobile_playback.go
- linux/internal/server/mobile_test.go
- linux/internal/server/playback.go
- linux/internal/server/recorders.go
- linux/internal/server/server.go
- linux/internal/server/sink.go
- linux/internal/server/topics.go
- linux/internal/server/v2_cameras.go
- linux/internal/server/v2_events.go
- linux/internal/server/v2_evidence.go
- linux/internal/server/v2_servers.go
- linux/internal/server/v2_video.go
- linux/internal/server/v2_views.go
- linux/internal/store/migrate.go
- linux/internal/store/mobile.go
- linux/internal/store/models.go
- linux/internal/videogw/videogw.go
- linux/web/src/admin/CamerasSection.tsx
- linux/web/src/admin/MobileFields.test.tsx
- linux/web/src/admin/MobileFields.tsx
- linux/web/src/api/v2.d.ts
- linux/web/src/operator/Playback.tsx
- linux/web/src/operator/TimelineBar.tsx
- linux/web/src/operator/timelineMath.ts
- linux/web/src/shared/RecordingSource.tsx
- linux/web/src/shared/Timeline.tsx
- linux/web/src/shared/events.ts
- linux/web/src/shared/recordingSource.css

## Hardware live-view admission correction

Owner confirmed successful passive enrollment/control connection, validated trusted HTTPS access and DNS from the management host, and restored the external MediaMTX service after stopping it during testing. Local HLS returns a valid 1080p30 AVC master playlist. The dashboard showed the passive camera offline: the v1 and v2 status converters used managed media engine readiness, while the passive agent only sets Ready after a successful viewer request, and the web tiles gate their first request on Online. Both converters now admit an assigned connected passive onboard camera before its first read, reporting "Connected; live on demand" until recent successful media reads. No polling, new transport, policy/retention change or agent rebuild. This treats Online for passive cameras as admission/reachability rather than proof of current capture; optional unconfigured or failed upstream HLS can still fail when opened. Added table-driven v2 status regression cases; full build, test execution, v1 integration and real browser playback not yet verified. No deployment or source recording changes made by this commit.

## Passive playback and WebRTC performance candidate

Hardware owner reported delayed live and intermittent slow playback. Pi source master playlist uses conventional fMP4 HLS, MediaMTX WebRTC is already enabled, and a completed 84 MiB file takes 0.648 s to SHA-256. Candidate caches eight verified MP4 indexes and 1 MiB block hashes, not video bytes. Every delivered init/piece byte is checked against hashes authenticated by the inventory whole-file digest; raw downloads and archive still use full verification. Two media workers retain a bounded three-second wait rather than immediate overload rejection. Optional locally configured WHEP signaling reuses the existing camera-scoped gateway and UUID session routes with a fixed loopback origin, bounded bodies, no credential forwarding or redirects. ICE media goes directly to the browser; no guessed candidate injection. WebRTC requires actual browser reachability of the Pi ICE listener and valid MediaMTX ICE candidates. HLS remains available. Added cache and mock WHEP regression tests; not compiled/run here, actual ICE and latency unverified. No deployment, network, archive policy or MediaMTX configuration changes by this commit.

## Playback controller correction candidate

Owner reports WebRTC works after 2c41da5 but recorded playback still shows black while its playhead advances. Both web controllers advanced the synthetic clock without a ready decoder. Operator also replaced active mobile playlists on status/inventory events. Candidate holds playback time while buffering, follows actual media, avoids seeking while the decoder is seeking, starts operator HLS at the selected media time, shows buffering and does not reload known playable footage on inventory/status events. Mobile planning uses one-second minimum keyframe-aligned pieces rather than four seconds; ordinary plans retain four seconds. Added decoder clock regression; compilation, full tests and actual startup/seek latency not verified. Only management/dashboard rebuild required. No Pi or recording configuration changes.


## Passive playback startup fix — hardware verification (2026-12-13)

Implementation 3a6efad persists the native completed-index sidecar and authenticated block hashes in the private agent SQLite database at registration. Playback restores metadata and verifies requested blocks rather than scanning the full file on each cold cache miss. Existing registrations are backfilled during reconciliation; legacy misses can still prepare metadata on demand. The cache mutex no longer spans media or database I/O. Source recordings, existing uploader, MediaMTX, transport and server API are unchanged.

Verified on the owner's Linux build host and ARM64 Pi:
- `go test -v -race -count=1 -run 'TestPassive|TestSidecar' ./internal/recorder ./internal/playback` passed; `go vet ./cmd/sentinel-mobile-agent` passed; ARM64 build, target checksum, dynamic dependency resolution and execution passed.
- Agent replacement connected with its existing identity and configuration. The old binary was retained. The new agent is running detached, not yet installed as a persistent service.
- Before the fix, two initial requests timed out at approximately 10 s; successful init requests took 3649 and 5626 ms. After the fix, 12 distinct indexed onboard-only recordings (no committed archive copies in the agent ledger) produced 24/24 HTTP 200 responses using cache-bypassing browser fetches. Init mean 97.2 ms (30–300 ms); fragment mean 424.3 ms (180–807 ms). This is approximately 47.7x lower mean init latency than the two successful pre-fix measurements; recording samples differ, so this is not a matched-file controlled comparison. No timeout in this benchmark.
- An initial 59 s playback sample advanced 49.2 s despite sampled readyState 4. A subsequent 60 s instrumented run at 1x with the page visible advanced 60.0004 s with no observed pause, waiting, stalled, seeking, rate-change or long-task events. The first sample's intermittent interruption was not reproduced or assigned a cause.

Remaining: one legacy registration remained without an index while new recordings were prepared; investigate independently. Persistent service installation, full regression/CI and remaining acceptance gates are not established by these focused tests. This hardware result is not a blanket production acceptance or proof that every future network condition will be stall-free.

## Historical mobile archive — in-place playback candidate

Owner inventory: 1,047 existing recordings, 62.65 GiB, December 11–13, 2026, using the external MediaMTX offset-bearing capture filename and date directories. The existing uploader uses rsync and checks the remote SHA-256 before deleting local media. The candidate adds an opt-in read-only local archive backend to the existing mobile timeline, using one explicitly configured camera and mount root, additive schema 7, native sidecar metadata and authenticated blocks. It walks the source at startup and periodically, accepts complete fMP4 only, preserves the original bytes and names, deduplicates by immutable identity, never adds these files to the managed deletion journal, and routes init/piece/raw reads through the existing authorized mobile media path. Existing native upload requests can acknowledge an already imported identity only after verifying the local digest. The old passive Pi binary need not change. No host path is hardcoded in application code.

Configuration for future approved deployment: set SENTINEL_EXTERNAL_ARCHIVE_CAMERA to the existing mobile camera UUID and SENTINEL_EXTERNAL_ARCHIVE_ROOT to an absolute container path of a read-only bind mount of the existing archive. Only the all-role server supports this first slice. The source mount must not overlap Sentinel state. Initial indexing reads the archive once; normal HLS requests read authenticated blocks rather than rehashing the whole file. Raw downloads verify the whole identity before headers. Historical files without an uploader manifest have a newly computed digest, not independent proof of the original device digest; existing registered identities must match. An older server binary cannot resolve the new external paths: roll back with a consistent pre-migration DB backup if needed, accounting for new inventory since the backup. Do not run old and new servers simultaneously on the state dataset. Existing uploader and retention policy remain unchanged. Code and regression tests authored; build, full suite, real-media archive validation, mount permissions, transfer cutover, and hardware playback not yet verified. No deployment or main-branch merge.
