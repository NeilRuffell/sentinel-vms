# Mobile Camera — feature specification

Status: planning approved for documentation; implementation to be performed in Codex. Baseline: fork main at 3ebfa7f365638677d70c1df7de591ccecdc6f691. Scope: native Linux Sentinel server and web dashboard, plus an onboard Sentinel device service for Linux ARM64/Pi and portable Linux where practical. Maintain compatibility with existing desktop and phone clients; do not claim new native-client UI support until implemented/tested.

## 1. Objective

Support intermittently connected mobile cameras (dashcams, fleet recorders, body cameras) in the same dashboard as ordinary fixed RTSP/ONVIF cameras. Video is recorded continuously on the onboard device without network access, viewed remotely on demand, and optionally archived to Sentinel when approved network connectivity is available. The user sees one camera, one timeline, one set of bookmarks/events, and two distinct storage locations, not two cameras or two combined filesystem directories.

The existing Pi MediaMTX recording and native Sentinel playback are the starting point. Sentinel owns the mobile device relationship, inventory, archive transfer and playback routing. It must not require the current external Pi-to-TrueNAS uploader. The production system is not to be modified as part of development.

## 2. Add/Edit Camera experience

Extend the current Add Camera wizard's camera kind selector (next to Network camera and Use an iPhone) with **Mobile Camera**. When selected, the Recording server selector offers **Onboard device**, which identifies the recording owner and is not a fake local filesystem path or a second user-visible camera. Reuse the existing Name, Location, stream and camera identity fields as applicable. Pair/enroll the onboard service using Sentinel's existing secure device/recorder enrollment patterns; show actionable enrollment status. Preserve other camera kinds unchanged.

The following fields appear only for Mobile Camera in both creation and subsequent edit screens. Save and round-trip them through the native camera API/store.

| Setting | Required semantics |
|---|---|
| Onboard device | Paired device identity; connection status and last seen. |
| Automatic archive upload | Optional, recommended safe initial default off until explicitly enabled and configured. Off means the device can remain the sole recording location indefinitely. |
| Archive recording server | Existing Sentinel recording server/storage, selected when archival is enabled; no direct NAS credentials on device. |
| Approved networks | Explicit network allowlist/policy; no bulk uploads over unapproved, metered, unknown or indeterminate network by default. Show no network secrets. |
| Onboard retention after successful archive | User-configurable: delete after verified commit, retain for a configurable duration, or keep. Recommended initial default keep; never delete an unverified copy. |
| Persistent recording metadata | Mobile-only configuration controlling retention of known recording inventory after device disconnect. Recommended default enabled. Keep camera/time/bookmark identity regardless; disabling offline display must not delete video or annotations. Specify and document the exact control semantics in implementation. |

Show onboard space/health, archive status/backlog, last successful transfer, failure reason and connectivity in appropriate existing views without a separate management dashboard. Distinguish archive settings from existing normal-camera server retention. Onboard recording must continue when archive is off, misconfigured or unavailable. Finite device capacity must be reported: never silently delete unarchived footage to create space; any separate rolling overwrite policy is out of scope unless explicitly approved.

## 3. Recording identity and location inventory

A camera owns each recording regardless of where its bytes reside. Maintain persistent native Sentinel inventory for mobile recordings with stable immutable segment identity, camera UUID, UTC capture start/end, duration, byte size, integrity digest, and location/availability state. Exact schema and identifier encoding should reuse existing conventions where possible; a canonical device-issued identity must not depend on archive path, local timezone, upload time or current connection. Distinguish full/low quality where existing tier logic applies.

Use actual media timestamps/duration and canonical UTC rather than upload mtime or server timezone. Adapt existing MediaMTX UTC filenames (including fractional seconds and Z suffix) without assuming the host and container clocks use identical timezone rules. Preserve existing native file naming for fixed cameras. Handle historical import/backlog and collision/conflicting content explicitly; don't deduplicate different content merely because it overlaps or shares a filename.

Each completed segment can be onboard-only, present at both locations, archive-only, or known-but-unavailable. Track device inventory/revision and per-location health separately from recording identity. Store offline metadata server-side when enabled; do not erase last-known inventory on disconnect or failed/partial listing. Distinguish verified deletion from temporary unavailability. Reconcile authoritative complete inventories and incremental events idempotently after reconnect/restart, including recordings created while offline and files removed by confirmed retention. A stale inventory must be labeled as such.

## 4. Passive external recorder integration agent (owner clarification)

TrueNAS hosts the only Sentinel VMS. The Pi continues to record using its existing MediaMTX process, configuration, local recording directory and retention arrangements. The production-intended onboard component is a lightweight native agent, not a second VMS or managed recording server. Reuse Sentinel's enrolled control link, scoped video tokens, durable inventory and transfer protocol, and native fMP4 index/cut code behind a narrow interface. It must never start or supervise MediaMTX, configure the camera, change recording paths, run VMS detection, or apply central retention sweeps. The source directory, capture timezone and optional live origin are locally configured and never supplied by management. Original files are not renamed, copied into an intermediate recording tree or moved. The current managed-onboard implementation is only an explicit loopback test fixture and is not the Pi deployment.

- Secure device enrollment scoped to its own camera, credential rotation/revocation, heartbeat and last-seen state; authenticated control and media routes.
- Immediately register completed segments while connected; queue/reconcile metadata after offline periods. Detect closed segments through the existing completion mechanism, not repeated full scans as the primary trigger. Recovery scans are acceptable on startup or missed events.
- On demand, serve native indexed media through Sentinel's existing video plane; use local indexing instead of reading full remote files to build server-side indexes. Avoid idle full-resolution streaming or background downloading video on cellular. Metadata, status and user-requested viewing may use cellular; clearly disclose on-demand bandwidth.
- Agent applies locally observable approved-network policy before and throughout automatic bulk transfers, and suspends safely on interface/route changes. Unknown/metered/unapproved policy denies archive transfers; never infer approval solely from a VPN address or server reachability. Use actual route and reliable OS network identity/metering where available. Persist config securely for disconnected operation.
- Retry with bounded backoff, resume interrupted uploads, persist progress and handle restart. No new transfer if archival disabled; no delete until durable authenticated acknowledgment and retention policy permits.
- Provide a supported installation/configuration path in the repo for test devices; replacing the existing uploader on production requires separate owner approval and migration instructions.

## 5. Optional server archive

Uploads go to Sentinel through an authenticated native endpoint/link and to the chosen existing recording server's managed storage. Reuse the existing resumable/verified upload and recorder-side commit mechanisms as appropriate, but archive ordinary recordings, NOT evidence cases, and do not depend on cloud-only licensing or phone-camera APIs.

Require declared size and SHA-256, bounded quotas/part sizes/concurrency, resumable idempotent transfer, complete validation, atomic publication and durable commit (file and metadata, crash-recoverable). Acknowledgment only after the verified file is playable/registered at its canonical identity and durable; a duplicate valid request returns the same commitment. Conflicting content is rejected without overwrite/deletion. Interrupted/incomplete uploads are not advertised as playable. Server archive is preferred after commit, even if the device retains its copy. Never remove the device original based merely on HTTP request acceptance, bytes sent, an incomplete transfer or existence of a filename. Retention may delete the onboard copy only after verified acknowledgment and configured delay; persist that state through restarts.

No archive means no forced video transfer. Server archiving and existing server retention remain independent of device retention. If archived data expires and the device still retains a verified copy, it may become the available location again. Do not resurrect expired data through an upload loop; document policy and test it.

## 6. Unified playback

Extend existing Sentinel playback planning, HLS/piece/init routing, recording lists, snapshots, exports and evidence to resolve recordings by stable identity and availability rather than assuming one recorder per camera/time range. Reuse the native playback library and existing multi-recorder routing mechanisms where applicable; they currently require review for same-camera simultaneous locations. Keep one chronological media plan, with existing gap skipping/seeking behavior. Use server copy first when both copies match; fallback to accessible onboard copy when appropriate. Crossing locations may buffer but must not require the user to change source or manually refresh.

Archive reads and timelines must be independently available when the device is offline, slow, or flapping. No synchronous remote listing or index operation in the critical path of archive playback. Bound timeouts, concurrency and cancellation of remote requests. Use persisted inventory for timeline display and local indexes/native remote playback for media. If a device disconnects mid-playback, maintain archive playback and show/skip unavailable spans predictably, with an explicit unavailable state rather than a false recording gap. Reconnect should update availability without losing position. No false promises about playing bytes that only exist on a disconnected device.

Use existing timeline UI, with source information independent of quality/event/edge flags:
- Server/archive: distinguishable color or icon.
- Onboard/available: different color and/or wireless/device icon.
- Onboard/unavailable: visibly different pattern, tooltip and accessibility label; not a true gap.
- Both: one entry, prefer archive; optional tooltip indicates onboard copy exists.

Maintain legend, accessibility (not color-only), current playback position and gap seeking. Refresh on recording registration, archive commit and connectivity changes using existing event/subscription/refresh machinery where possible; no manual refresh. When connected, define immediate as event-driven after close/commit; aim for inventory/timeline update within two seconds on a healthy test LAN and report measured timing. No zero-latency guarantee over disconnected networks.

## 7. Bookmarks, events, evidence

Keep all bookmarks, event/ALPR markers and evidence associations linked to camera identity and UTC wall-clock time, never current storage location. Existing annotations must survive archive, reconnect, restart and loss of device availability. Preserve existing fixed-camera license plate recognition/search, RBAC and evidence features; do not introduce a new ALPR engine in this feature or imply new offline onboard ALPR support without verification.

Existing clip exports/snapshots/evidence must work across source transitions where all requested footage is accessible. If a requested range contains unavailable footage, return a clear error or use existing explicitly requested partial-export behavior; never silently misrepresent missing footage as a complete export. Existing evidence chain/integrity and audit semantics must remain intact.

## 8. Non-goals and acceptance

No union filesystem, storage-directory merging, duplicate camera entries, arbitrary new archive platform, cloud requirement, direct Pi-to-NAS transfer or production deployment. No rewrite of fixed camera recording or global playback engine. General-purpose, free self-hosted feature without hardware lock-in. Preserve upstream license and existing capabilities.

All acceptance gates in IMPLEMENTATION_PLAN.md must pass before production use. Do not treat UI-only mockups, happy-path uploads or compiled code alone as completion. Tests must exercise real fMP4 fixtures, native HTTP/playback routes, offline archive isolation, source transitions, retention, and access controls. State any untested native-client/device/hardware capability explicitly.
