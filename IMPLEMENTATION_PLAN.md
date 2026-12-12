# Mobile Camera — implementation and verification plan

Read AGENTS.md and MOBILE_CAMERA_SPEC.md first. Start in the isolated feature branch. No production actions. Baseline inspected: 3ebfa7f365638677d70c1df7de591ccecdc6f691; the installed production release was 3.6.1, so inspect compatibility rather than copying old source blindly.

## 0. Source mapping and baseline

Confirm the current branch, upstream license and CONTRIBUTING.md. Inspect these verified paths as starting points (not an exhaustive change list):
- `linux/web/src/admin/CamerasSection.tsx`: existing KindPicker, CameraEditor and recorder selector.
- `linux/internal/server/v2_cameras.go`, `cameras.go`, `recorders.go`: API, camera lifecycle/placement, existing recorder routing; find corresponding store schema/migrations and link config types.
- `linux/internal/server/v2_phone_cameras.go`: enrollment/key lifecycle reference only; do not make mobile cameras cloud-only.
- `linux/internal/link/remote/recording.go`, `linux/internal/link/recording.go`, `linux/cmd/sentinel/controllink.go`: recorder link and media communication; inspect role/enrollment/heartbeat and permissions.
- `linux/internal/playback/library.go`, `plan.go`, `linux/internal/recorder/playback.go`, `recordings.go`, `linux/internal/server/playback.go`: indexing, listings, piece/init routes, timeline/export/snapshot.
- `linux/internal/server/v2_uploads.go`, `linux/internal/store/uploads.go`, `linux/internal/recorder/import_mac.go`: existing staged transfer and hash-verification primitives; current upload path is evidence/cloud-oriented, not a ready-made ordinary recording archive API.
- `linux/web/src/operator/Playback.tsx`, `TimelineBar.tsx`, `timelineMath.ts`, `linux/web/src/shared/Timeline.tsx`, `linux/web/src/viewer/usePlaybackEngine.ts`: timeline, gap handling, playback engine.
- `linux/internal/store/bookmarks.go`, `linux/internal/server/bookmarks.go`: persistent time-based annotations; inspect events/evidence/ALPR routes and existing tests.
- `linux/api/openapi.yaml`, generated web API types, native client compatibility, packaging and CI workflows.

Document actual reuse points and any necessary new code before changing architecture. Run baseline build/tests or record precise environment blockers. Use Go version pinned by linux/go.mod (1.27.1 at baseline), Node 22+ per CONTRIBUTING.md, and locked dependencies. Keep fixture data disposable.

## 1. Configuration, identity and compatibility

Add additive mobile settings and segment/location inventory schema, API validation, permissions and generated types. Extend Add/Edit Camera UI with conditional settings only for Mobile Camera and existing onboarding UX. Existing camera behavior/defaults remain unchanged. Define immutable IDs, UTC time mapping, available/unavailable states, archive preference and retention policy. Test migrations from existing database, create/edit round trip, invalid configurations, auth and legacy clients. No fake camera UUID or recorder ID that breaks existing foreign keys.

## 2. Passive agent correction: onboard device, registration and playback

Keep the existing Pi MediaMTX installation as the sole recording writer. Do not deploy SENTINEL_ONBOARD managed mode; it is now restricted to an explicit synthetic loopback fixture. Implement a distinct passive agent entrypoint reusing remote.LocalRecorder, enrolled control link, camera-scoped video tokens, native fMP4 parser/plan and the existing archive part protocol. Persist the mapping from a canonical UTC segment name and identity to its local source basename. Resolve only from the locally authorized source directory, never from a management-supplied filesystem path. Reject ambiguous local timestamps, traversal, symlinks and incomplete or actively written segments; closed-segment notifications plus bounded recovery scans must establish completion. Store indexes and state outside the source tree. No source changes, new writer, MediaMTX supervisor, camera-control operations, continuous live pull, generic recording retention or storage migration. The first hardware tests use read-only access, archive disabled or keep retention, and disposable data. Test original-file hashes and names before/after every run. Reuse the previous server-side timeline/transfer work; do not replace the VMS. Verify offline recording independently of agent crashes and revocation. Only after this slice passes should we wire approved-network transfers, actual external recorder live view, long mixed-source exports and deletion recovery.

## 3. Archive upload and verified handoff

Reuse staged upload/checksum/commit components with a recording-specific path, not evidence/cloud licensing. Implement actual approved-network checks, resumable transfers, durable idempotent server commits, server-side registration and authenticated acknowledgment. Implement retention after successful commit, including safe restart behavior. Test interrupted upload, lost acknowledgment, hash mismatch, quota/disk full, unauthorized access, network switch to metered, upload disabled, retention delay and file deletion only after durable commit. Keep local video intact on any failure.

## 4. Native unified playback and UI

Extend source-aware recording discovery/resolution and playlist planning. Keep stable identity across handoff, use archive preference, route init/piece/file requests to the correct source, and preserve existing HLS seeking behavior. Avoid remote I/O blocking archive playback; test slow/hung/disconnected device independently of archive playback. Update existing seekbar, legend and availability markers, and subscribe/refresh on registration/commit/connection changes. Verify both source transitions, deduplication and reconnect without manual refresh. Use native existing export/snapshot/evidence handling where possible and test cross-source ranges; verify bookmark/event persistence and old client behavior.

## 5. Integration, security and packaging

Exercise a central Sentinel server and simulated onboard device as isolated processes with real fMP4 samples and temporary data. Add ARM64 build/packaging and service configuration docs for authorized deployment later. Validate device credential scope/revocation, path traversal and metadata validation, request quotas, integrity, replay/idempotency, redacted logs, concurrent transfer/disconnect/retention, crash recovery and existing features. Verify old network and iPhone camera flows. Review any changes to public APIs and client decoding. Do not build a new UI client or ALPR subsystem unnecessarily.

## Mandatory automated acceptance matrix

| ID | Test | Pass condition |
|---|---|---|
| M01 | Create/edit mobile vs fixed/iPhone | Mobile-only settings appear and persist; other kinds unchanged. |
| M02 | Pair/revoke and scope | Only authorized camera/device access; revoked/foreign credentials denied. |
| M03 | Offline recording | Device records with no server/network; local files remain intact and playable. |
| M04 | Connected close event | New completed segment registered and timeline auto-updated; measure healthy-LAN target <=2 s after close. |
| M05 | Offline backlog/restart | Reconnect/restart reconciles all completed segments exactly once, without deleting last-known inventory on failed listing. |
| M06 | Archive off | Device-only playback works; no bulk upload or deletion. |
| M07 | Network policy | Unapproved, metered, unknown, and mid-transfer route changes prevent/suspend bulk upload; approved route permits it. |
| M08 | Resume/idempotency | Kill connection/device/server mid-transfer; resume safely, no duplicate archive or timeline entry. |
| M09 | Corrupt/partial/full disk | No playable archive or success acknowledgment until valid commit; original survives. |
| M10 | Verified commit/lost ACK | Repeated commit returns same verified identity; no overwrite or premature deletion. |
| M11 | Retention variants | Keep/delete/delay honored only after durable acknowledgment; persisted across restart. |
| M12 | Mixed timeline | Actual native playback across onboard->archive and archive->onboard, including gap seek; one timeline entry per recording. |
| M13 | Device disconnected/hung | Archived playback, seek and export unaffected; no remote critical-path wait; unavailable spans accurately labeled. |
| M14 | Mid-playback disconnect/reconnect | Clear unavailable state and recovery; no false permanent gaps or timeline reset. |
| M15 | Handoff and cache | Archive preferred after commit; stable URLs/identity or compatible routing, no stale remote reads after deletion; update auto-propagates. |
| M16 | Annotation persistence | Same camera/time bookmarks, events/ALPR markers and evidence associations before/after handoff, offline and restart. |
| M17 | Export/snapshot/evidence | Native cross-source export and snapshot where accessible; unavailable range handled explicitly; evidence integrity preserved. |
| M18 | Timestamp/identity | UTC fractional filenames, timezone/DST and overlapping/duplicate/conflicting segments handled without wrong timing/deduplication. |
| M19 | Regression and migration | Existing data, fixed cameras, existing APIs, normal recording modes and standard playback unaffected. |
| M20 | Security/robustness | Scope, path traversal, malformed media/metadata, replay, bounded resource usage, secret redaction and concurrent fault handling tested. |
| M21 | Build and platform | Linux/web builds pass; ARM64 artifact built; native client compatibility tests as environment permits. Hardware deployment not implied. |

Tests should assert server/API inventory and actual playback media results, not rely on manual UI inspection. Use fixture identity, counts, timestamps and hash comparisons. Offline/slow-source tests must demonstrate archive latency independent of the remote outage (compare with archive-only baseline; report measured latency). Add frontend tests for visual/source state and timeline math, with accessibility labels. Do not hardcode production paths or credentials.

## Build/test commands (from inspected upstream documentation)

```sh
cd linux/web
npm ci
npm run test
npm run build
cd ..
go test ./...
go build ./cmd/sentinel
```

Run targeted race/concurrency tests on affected Go packages (where supported), API generation (`npm run gen:api` when schema changes), upstream CI and ARM64 build using existing release tooling. Upstream CONTRIBUTING.md also requires Mac build/tests; if the Linux Codex environment cannot run Swift/macOS tests, explicitly record that gate as outstanding and use appropriate CI before declaring compatibility.

## Delivery gate

Deliver a reviewable branch with implementation, migrations, tests and documentation. Include test commands/results, M01–M21 pass/fail/not-run report, known limitations, architecture decisions, changed files, API compatibility and migration/rollback instructions. Do not merge automatically. No production rollout before separate owner approval and successful integration/hardware verification. For upstream contribution, follow CONTRIBUTING.md: discuss large feature in an issue, keep PR focused, CI green and actual contributor DCO sign-off. No upstream issue/PR submission without authorization.
