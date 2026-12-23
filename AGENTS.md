Keep AGENTS.md updated with project status. Before writing or speaking, read the `empathy` skill. As you work, commit using the guidelines provided in the `caveman-commit` skill.

## Status

brosa is a Go CLI that saves browser extensions and their data as snapshots, then restores them in other browsers. v1 covers Chromium browsers on macOS. The spec is https://github.com/jvxz/brosa/issues/1.

- **Done:** `save`, `list`, `restore` and `undo`, unencrypted. `restore` only works into Helium (`chromium_install.go`), and has only been tested in throwaway profiles.
- **Not saved yet:** password managers' data, non-store extensions' files, and settings of extensions built into a browser, such as Helium's uBlock Origin.
- **Next:** test other Chromium browsers, then encryption.

Test with `go test ./...`. After changing how installs work, also run `BROSA_TEST_HELIUM=1 go test -run RealHelium -v`, which drives real Helium with throwaway profiles. Never commit a snapshot: they hold logins.

## Agent skills

### Issue tracker

Issues and specs live in GitHub Issues on `jvxz/brosa`, via the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

The five default labels, each named after its role. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: `GLOSSARY.md` and `docs/adr/` at the repo root. See `docs/agents/domain.md`.
