# Development instructions — Sentinel Mobile Camera

Read [MOBILE_CAMERA_SPEC.md](MOBILE_CAMERA_SPEC.md), [IMPLEMENTATION_PLAN.md](IMPLEMENTATION_PLAN.md), [CONTRIBUTING.md](CONTRIBUTING.md) and the relevant upstream architecture and API docs before changing application code. This is a native, general-purpose mobile recording feature, not a project-specific storage workaround.

## Mandatory rules

- Work on `feature/mobile-camera` in the fork, never directly on upstream or main. Inspect the actual checked-out source and upstream changes; the planning baseline is 3ebfa7f365638677d70c1df7de591ccecdc6f691. Do not downgrade to the production 3.6.1 revision merely to match earlier experiments.
- Reuse Sentinel's camera management, recording-server enrollment/control and video plane, MediaMTX recording, fragmented MP4 parser/index/plan, timeline, bookmarks, event, evidence, authorization and upload primitives. Extend shared code with narrow, backward-compatible abstractions. Do not introduce a parallel VMS or reinvent working code.
- Exactly two logical storage locations for a mobile camera: onboard and optional server archive. No union mounts, symlink farms, filesystem synchronization daemons, extra central containers, custom standalone indexers or direct device-to-NAS upload. TrueNAS is simply the existing server's storage backend.
- Retain the existing camera UUID and stable recording identity independent of location. Preserve timestamps, annotations and native playback behavior.
- No paid/cloud-only dependency, external account, proprietary recorder or continuous cellular video upload required. No new GPL/AGPL dependencies; follow CONTRIBUTING.md and the project's license. Use existing dependencies where practical.
- Treat mobile devices and all submitted metadata/files as untrusted. Use existing secure enrollment, revocation, transport security, camera scoping, audit and secret redaction; fail closed. No arbitrary server-side path reads, insecure TLS exceptions or unauthenticated media endpoints. Device credentials must not grant operator/admin access.
- All database migrations are additive and compatible with existing installations; default legacy camera settings must preserve previous behavior. Update API schemas and generated types through existing tooling. Preserve older clients and ordinary network/iPhone camera paths.
- Keep recording operational independently of connectivity or archive service. Bounded retries and resource use; remote outage cannot block local archive reads. Never delete device footage before verified durable commit and configured retention permits it.
- Production is out of scope: do not SSH to, deploy on, reset, modify, restart or delete anything on the user's Pi, TrueNAS, running Sentinel, or rPI-dashcam repo. Use isolated temporary data, loopback/fake devices and test fixtures. No real credentials, footage, hostnames or personal paths committed.
- Do not remove working features to make tests pass. No unrequested refactors, formatting churn or speculative architectural layers. Keep commits reviewable; follow upstream contribution rules (including DCO sign-off by the actual authorized contributor for upstream submission). Do not impersonate a signatory.
- Record tests actually executed, results, failures and unverified assumptions. Never claim a test passed when not run. No production approval until mandatory acceptance gates pass and the owner separately authorizes deployment.

## Implementation workflow

Start by mapping existing source paths and call sites to the spec, then implement and test in vertical slices in the implementation plan. Continue through the planned slices where feasible; if a necessary design conflicts with an agreed requirement, report the conflict rather than silently weakening it. Treat the spec's suggested implementation details as proposals, not license to invent new subsystems. Preserve the owner's requirements. Final review must include changed files, migration/compatibility notes, tests and remaining limitations. Do not merge or deploy automatically.
