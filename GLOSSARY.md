# Rainforest Domain Glossary

## Terms

- **Rainforest** — Unofficial cross-platform desktop client for Amazon Photos focused exclusively on one-time uploads, one-way folder backups, transfer queue tracking, and recovery downloads.
- **CredentialStore** — OS-protected local vault (`internal/credstore`) persisting region, canonical Amazon session cookies (`session-id`, `ubid-*`, `at-*`), and optional host overrides.
- **Store** — Local SQLite persistence layer (`internal/store`) managing `settings`, `backup_rules`, `tracked_files`, `transfers`, and `transfer_items` without indexing remote cloud libraries.
- **UploadPlan** — Pre-execution summary of dropped or selected local paths (photo/video counts, total bytes, skipped unsupported files, destination capability, and local-only preview metadata).
- **Transfer** — A batch `upload`, `backup`, or `download` job progressing through `queued`, `running`, `paused`, `completed`, `partial`, `failed`, `cancelled`, or `unconfirmed` stages.
- **TransferItem** — A single media file within a `Transfer` with status `queued`, `running`, `confirmed`, `unconfirmed`, `album_pending`, `skipped`, `failed`, or `cancelled`.
- **Confirmed vs. Unconfirmed Item** — An upload item is `confirmed` only when the SDK returns a verified remote node ID; interrupted or uncertain transfers stay `unconfirmed` until startup reconciliation queries remote MD5/name before retrying.
- **Destination Probe** — Read-only validation of an exact target under current credentials; `pending`, `readable`, or `failed`, independent of regional evidence.
- **AlbumPending** — Uploaded media has a saved Node ID but album membership has not succeeded; retries associate that ID without uploading again.
- **BackupRule** — A one-way automatic backup configuration for a local folder (`include_videos`, `schedule_mode`, `interval_minutes`, `conflict_policy`, `destination_node_id`, `status`).
- **KeepFolderStructure** — Upload and backup option, on by default, that mirrors local subfolders under a folder destination; album destinations stay flat.
- **Mirrored folder** — Remote folder found or created by exact name to match a local subfolder; its relative path is stored per item as `remote_dir`.
- **TrackedFile** — Local file baseline (`rel_path`, `size`, `mtime_ns`, `md5`, `remote_node_id`, `status`) used to detect new or modified files during incremental backup scans.
- **Mid-Write Stability Check** — Pre-upload and post-upload verification of `size` and `mtime_ns` so actively written files are skipped/deferred and never marked `confirmed`.
- **SourceUnavailable** — Backup rule state (`source_unavailable`) entered when the local source directory is missing or on a disconnected volume.
- **ReconcileOnStartup** — Startup pass that checks `running` or `unconfirmed` items against remote MD5/name metadata to promote completed uploads to `confirmed` or mark interrupted ones for safe retry.
- **RecoverySource** — A confirmed local transfer-history item or remote folder/album entry selectable for verified recovery download.

## Architectural Sources of Truth

- Core engine, SQLite state store, one-way backup & reconciliation: `docs/adr/0001-rainforest-architecture.md`
- MyGo desktop shell: `docs/adr/0002-mygo-desktop-shell.md`; web sign-in and localization: `docs/adr/0004-web-sign-in-and-native-i18n.md`
- Native MyGo UI (`internal/view`): `docs/adr/0005-native-ui.md`
- Mirrored folder structure and read-only destination picker: `docs/adr/0006-mirrored-folder-structure.md`
