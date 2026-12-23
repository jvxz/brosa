Keep AGENTS.md updated with project status. Before writing or speaking, read the `empathy` skill. As you work, commit using the guidelines provided in the `caveman-commit` skill.

## Status

brosa is a Go CLI that saves browser extensions and their data as snapshots, then restores them in other browsers. v1 covers Chromium browsers on macOS. The spec is https://github.com/jvxz/brosa/issues/1.

- **Done:** `save` and `list`, unencrypted. `save` leaves out password managers' data and doesn't save non-store extensions' files yet.
- **Next:** `restore` and `undo` for Helium, following ADR 0004.

Test with `go test ./...`. Never commit a snapshot: they hold logins.

## Agent skills

### Issue tracker

Issues and specs live in GitHub Issues on `jvxz/brosa`, via the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

The five default labels, each named after its role. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: `GLOSSARY.md` and `docs/adr/` at the repo root. See `docs/agents/domain.md`.
