# Runtime container users (2026-12-12)

Trivy DS-0002 alerts #69–#72 identified a real default-root issue in the four application runtime images. The `runtime` targets now declare stable numeric users:

| Service | Runtime UID:GID | Image-owned writable data |
| --- | --- | --- |
| DSP | `10001:10001` | `/var/openads/assets/dsp-write`, owner `10001:10001`, mode `0750` |
| SSP | `10002:10001` | None; GID `10001` permits reading DSP's immutable assets |
| DMP | `10003:10003` | None by default |
| Console | `10004:10004` | None; executable and static UI remain root-owned |

Only DSP's asset-store directory is assigned to its service user. Its parent directories remain root-owned `0755`. Existing application permissions remain in force: asset directories `0750`, temporary asset directory `0700`, temporary files `0600`, and published immutable files `0440`. SSP keeps the existing read-only volume mount; its shared group grants no write permission even if the mount is accidentally made writable. DMP and Console do not join the asset group.

## Runtime and development targets

Build deployment images explicitly with `--target runtime` and the intended `TARGETARCH`. The existing image workflow does this. Console's only final stage is `runtime`; DSP, SSP and DMP retain their separate final `dev` stage. The development Compose configuration explicitly selects `dev`, runs Air, and writes build output into host-bound `/src/tmp`. Its existing development user behavior is unchanged and is outside runtime-image acceptance. A bare build of one of those three Dockerfiles still selects `dev`.

Trivy v0.77.0's Dockerfile check reports no DS-0002 after the runtime `USER` declarations, even though the separate development stages remain unchanged. The scanner result alone therefore does not establish the runtime process identity; the native image checks below also inspect the actual default PID 1 UID/GID.

## Data volumes and explicit user overrides

A new empty Docker named volume mounted at `/var/openads` is initialized from the DSP runtime image's directory layout. Initialize it through DSP before attaching SSP's read-only view. Preserve the existing SSP setting `OPENADS_ASSET_STORE_ROOT=/var/openads/assets/dsp-write` when sharing that volume. Do not broaden the asset directory or file modes to make another user work.

Docker does not repair ownership in existing volumes. A previously root-owned asset volume needs an explicit maintenance migration before adopting the default runtime users: stop the writer and readers, take and verify a backup, identify the exact volume and `/var/openads/assets/dsp-write` subtree, reject unexpected symlinks or special files, and change ownership only of that subtree's existing regular files and directories to `10001:10001`. Keep its existing restrictive modes and immutable-file permissions. Use a one-time maintenance container with only that volume mounted, and do not change ownership of unrelated paths or other services' data. Validate DSP upload and SSP read access before resuming service. This change did not migrate any existing volume.

`build-release.py` creates reproducible binary archives rather than launching application containers. The shared sandbox, recovery runner and Console E2E runner deliberately use the invoking host's explicit UID:GID for private bind-mounted evidence, assets, TLS files and journals. Those overrides remain authoritative and unchanged. Keep the existing corresponding private host directory ownership; do not replace these overrides with the image UID. If deploying DMP's optional journal as its default image user, provision only its independent journal parent for UID `10003`, and preserve the application's `0700` journal-directory / `0600` file requirements. No journal default or validation was changed.

## Verification

Local evidence is under `/tmp/openads-alert-remediation-20261212-r1/runtime/`. The candidate images were built on the native `linux/arm64` daemon from a snapshot of current tracked source files; this is separate from final fixed-commit release/E2E acceptance.

- Real Trivy v0.77.0 scans of only the four current Dockerfiles: baseline four HIGH DS-0002 findings; candidate zero MEDIUM/HIGH/CRITICAL findings. The same embedded policy set was used on both sides. The existing LOW missing-HEALTHCHECK findings remain when scanning all severities.
- All four actual default entrypoints returned `/healthz` successfully with all capabilities dropped and `no-new-privileges`; PID 1 used the table's nonzero UID/GID. The service executable was not writable, and Console served its root-owned static UI.
- A dedicated fresh named volume copied up the DSP asset root as `10001:10001:0750`. The actual DSP management API uploaded a PNG successfully (`201`), producing an immutable `0440` file. A default-user SSP container read its matching SHA-256 through a read-only mount, could not write through that mount, and still could not write with a writable mount. DMP and Console could not access the asset root.
- All four runtime images accepted the existing explicit host `501:20` override and wrote to the private host bind. DSP also successfully uploaded through its real API using that override and the existing `OPENADS_ASSET_STORE_ROOT` configuration. Docker Desktop/APFS host-side ownership and mode mapping is recorded separately from container process identity; it is not treated as Linux filesystem permission evidence.

The validation used only its own containers, network and new named volumes, and removed those resources afterwards. It did not alter existing volumes or run a global cleanup.
