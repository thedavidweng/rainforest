# AGENTS.md

- Run `mise run gate` before every push (`hk.pkl` enforces this on `pre-push`).
- Keep this single root `AGENTS.md`; never add `CLAUDE.md`, `GEMINI.md`, `.cursorrules`, `.windsurfrules`, or `.clinerules` (CI fails the build if one appears).
- Standards baseline: `thedavidweng/home` (`docs/standards.md`).
- Local adapters: [domain](docs/agents/domain.md) · [issue tracker](docs/agents/issue-tracker.md) · [triage labels](docs/agents/triage-labels.md) (`thedavidweng/rainforest`, labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`).
- Domain docs: root `GLOSSARY.md` + `docs/adr/` (core engine/SQLite/one-way backup: `0001`, MyGo shell: `0002`, web sign-in/i18n: `0004`, native MyGo UI: `0005`, mirrored folders: `0006`).
- Skills (reference only; install project-level via `npx skills add <pkg> -a codex`): `mattpocock/skills` (engineering/review), `emilkowalski/skills` (design/UI/motion), `thedavidweng/skills` (maintenance).

## Code principles

1. Self-explanatory code, minimal comments. Write a comment only for a constraint the code cannot express. Decision rationale goes in `docs/adr/`, conventions go here. CI enforces a comment budget of 5% of non-test Go lines.
2. Product scope is strictly one-time upload, one-way folder backup, transfer queue, and lightweight recovery download. A read-only destination folder picker and mirroring local folder structure on upload and backup are in scope. Never add cloud photo wall, gallery timeline, AI search, album/folder manager (create, rename, move, delete), or trash UI pages.
3. `internal/gui`, `internal/core`, `internal/engine`, `internal/store` and `internal/credstore` never import MyGo. The native views in `internal/view` import only `github.com/egoist/mygo/ui` (and its sub-packages); the root `github.com/egoist/mygo` package lives only in the root `main` package.

## Verification

`mise run gate` (and `mise run check` in CI) must pass before every push.
