# Recording lifecycle integration audit and migration plan

Baseline: d5dc029 (deployed and visually accepted by operator). Development branch: feature/recording-lifecycle. This document is a design and review gate, not authorization to move or delete production media.

## Verified findings

| Existing component | Current mobile extension | Required consolidation |
| --- | --- | --- |
| Recorder enrolment, scoped authentication, config snapshots and event outbox | Passive device uses these existing facilities | Keep |
| Native playback library, fragment plan and gateway, timeline, evidence vault | Mobile plan resolves per-piece location; external reader uses native fragment operations with persisted block hashes | Keep availability-aware routing and verified cold reads; do not regress to whole-file hashing for each request |
| Recorder recordingsRoot, storage monitor, storageInfo and directory migration | Native mobile archive writes under recordingsRoot; historical archive is a separate read-only source | Use recorder-owned storage abstractions for managed destinations, expose actual archive disk separately when it is on another filesystem |
| Ordinary retention.go | Ordinary filenames/tier folders swept; mobile UTC archive names are outside ordinary candidate enumeration | Share policy resolution and age/pressure candidate ordering, but require verified publication identity and recorder lifecycle journal for removal |
| mobile_archives recorder journal and EventArchiveExpired outbox | Native upload inserts a journal record; external import inserts central mobile_segments and mobile_external_archives only | Adopt verified historical recordings through the recorder's publication lifecycle, not a second deletion engine |
| Native archive expiry | Global default retention measured from verified publication; separate age pass, no mobile candidates in the disk-pressure pass | Explicitly define per-camera archive retention basis and safe pressure policy; no implicit expiry of newly adopted backlog |
| External scanner | Single camera/root configured by environment, bounded recursive scan, read-only file verification | Compatibility adapter during migration; eventually remove special handling once all sources are safely adopted |
| Independent Pi uploader | Existing rsync/hash/delete service is separate; passive agent native archive mode is keep-only | One transfer owner after an explicitly approved handover; do not enable competing source deletion |

Code anchors: linux/internal/recorder/{retention,recordctl,storage,storagedir,mobile_archive,store}.go; linux/internal/server/{mobile_archive,mobile_external_archive,mobile_playback,mobile_export,playback}.go; linux/internal/store/{mobile,migrate}.go; linux/internal/link/mobile.go. Existing ordinary recordings may be filesystem-indexed rather than stored in a universal SQL catalogue; do not create a replacement catalogue merely for uniformity.

## Target and sequence

1. **Common ingestion contract (this change).** Use one immutable MobileSegment metadata validator at enrolment inventory, historical registration and native publication boundaries. Move external metadata transactions to Store, preserving their authorization separation, idempotency and existing schema. No file mutations or migration.
2. **Recorder-owned archive lifecycle.** Design one verified publication/adoption journal operation reused by native transfer and historical adoption; represent source location separately from ownership, using rooted validated relative paths. Keep readonly imports explicitly unmanaged until adoption. Reuse existing recorder configuration, storage reporting and recording roots where appropriate. Support the current separate ZFS dataset without assuming hardlinks or rename work across datasets. Do not copy the full historical archive, move it or make it writable without an approved migration strategy. A dry run must enumerate identities, bytes, conflicts, disk boundaries and proposed ownership before making changes.
3. **Unified retention.** Extend the existing recorder sweeper rather than adding another periodic deletion service. Resolve effective camera policies consistently, use the same low-res/buffer/full-res pressure ordering, measure free space on the actual destination filesystem, and use the archive journal and durable outbox for mobile state transitions. Decide capture age versus publication age explicitly. No deletion merely because a file is indexed. Make deletion crash-recoverable, idempotent and resistant to stale uploader replay; do not sacrifice unverified onboard footage or locked evidence. Protect active writes, enforce scoped permissions and audit decisions.
4. **Transfer ownership.** Preserve passive MediaMTX writer. Verify native transport/approved-network enforcement, durable verified receiver acknowledgement, retry and restart behavior, and passive agent deletion/retention (currently keep-only). Test isolated first. Cut over only after inventory/hash reconciliation; stop legacy transfer before native transfer can delete any local file. Keep rollback and independent backups.
5. **Management UI.** Extend existing camera/recorder storage and retention settings with archive-aware inventory and authorized manual deletion, only after backend ownership and safeguards work. Keep timeline colors, source tooltips and stationary loading feedback. No parallel management app.

## Acceptance gates

- Synthetic standard/mobile/imported recording cases on disposable data; complete Linux Go race suite, web tests/build and real process e2e.
- Identity/digest/index parity across all ingestion paths; malformed/conflicting, interrupted, unmounted, duplicate/replayed and partial media fail closed.
- Adoption dry-run and reconciliation of existing archive before any writes; no duplicate bytes or unapproved relocation; no path traversal, symlinks, or unrelated dataset access.
- Simulate failure before/after publication, expiry, unlink and outbox update; restart/reconcile; never resurrect expired media. Scope deletion to explicitly managed verified copies and preserve evidence vault.
- Per-camera age and destination-specific disk-pressure tests, mixed ordinary/mobile candidate ordering, read-only import exclusion, unavailable device and transfer races.
- Compare actual TrueNAS and Pi playback startup/seek/continuous playback logs against the working baseline; preserve source selection and low-latency indexed playback.
- Real hardware network transitions, verified transfer and source retention; staged rollback before stopping legacy uploader. Full historical import counts and byte hashes verified before any policy is enabled.

## Status

This branch begins the refactor only. No schema change, permissions change, production deployment, file migration, retention activation, legacy uploader change or merge. Newly added regression tests are not run until a full source/toolchain environment is available. Lifecycle adoption, retention and transfer handover remain unimplemented. The production archive remains read-only.

## Recorder journal / retention consolidation follow-up

The native recorder journal now centralizes verified publication and preserves the initial publication timestamp on replay. Recorder-side schema adds an idempotent delete_pending flag; expired remains the permanent replay tombstone. The shared retention sweeper now includes journal-owned native mobile copies in ordinary full-res disk-pressure ordering (same filesystem, no hardlinks). Age retention still uses the existing server default/publication-time semantics. Pending deletion recovery runs even with age expiry disabled. Before native unlink, the recorder checks the actual file against its immutable content identity and durably records the intent; expiry is delivered through the existing outbox after directory sync. Read-only external imports are deliberately excluded until explicit adoption. These changes affect native managed archives only and remain unbuilt/untested. Tests cover old journal schema, pending removal recovery, replay, replaced-file rejection and mixed ordinary/native pressure ordering. Open gates: external adoption/destination configuration and actual filesystem accounting, retention policy for remote-owned mobile cameras, storage moves/recovery, full Go integration and hardware acceptance. No permissions changes, migration of existing media, deployment or retention activation.

## Historical adoption preflight

Operator-provided Ubuntu output at 632ff57 confirms targeted race-enabled regression tests passed in link, recorder, server and playback; store compiled with no matching tests. Native archive read tests measured approximately 4.5–4.7 ms for connected/offline/stalled device cases in the synthetic fixture. Full suite and hardware acceptance remain outstanding.

Add a read-only Sentinel CLI mode: `-archive-adoption-preview` uses existing external camera/root environment configuration and `-data`. It opens sentinel.db with mode=ro/query_only, never starts services or invokes schema migrations, reads indexed external identities and native journal collisions, then verifies actual files using the existing fMP4 index and shared rooted read-only file helpers. Reports verified media bytes, missing/unindexed/unavailable/conflicting/rejected counts, archive disk capacity and capture range. A non-ready result exits 2. A successful result is a point-in-time preflight only, not ownership or permission to delete: a concurrent uploader can change the inventory, and adoption must recheck each identity. No media or journal records are changed. CLI and regression tests not yet executed.

## Explicit read-only reconciliation (development branch)

The CLI now has `-archive-adoption-apply` in addition to the read-only `-archive-adoption-preview`. The apply command uses the same configured external root/camera, reopens every indexed recording and verifies its entire content digest and fMP4 index before registering a matching identity in the **existing recorder journal**. It never renames, copies, links, overwrites, or deletes media. Existing managed journal entries are rejected. The recorder journal gains the backward-compatible `managed` column (default 1); external imports are marked `managed=0`. Native age/pressure retention and native upload publication explicitly exclude these read-only registrations. The external archive reader remains the playback source.

This is **metadata reconciliation**, not permission to delete old footage. The legacy uploader and existing production archive must remain unchanged until dedicated source ownership, per-volume retention, transfer reconciliation, and hardware acceptance are complete. Unindexed or conflicting physical files stay untouched and are listed as exclusions. `partialReady` and `journaled` report actual accepted entries even when archive-wide `ready` is false. This is additive source bookkeeping; it is not a second video catalog or player.

Apply requires an operator-controlled maintenance boundary, a database backup and a writable data mount; keep the external archive mount read-only. This branch has not been applied to the TrueNAS system. No file ownership, recording retention, or legacy uploader settings have changed.
