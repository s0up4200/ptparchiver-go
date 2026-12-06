## Module design

- Build deep modules: a lot of behaviour behind a small interface. Before you
  add a wrapper or helper, apply the deletion test: keep it only if deleting
  it would spread complexity across its callers.
- Add a seam only where two adapters vary across it, usually production
  plus a test fake.
- Pass dependencies in, and return results.
- Use a reducer when state is several flags that can contradict each other.
- The interface is the test surface. After you deepen a module, replace the
  tests of its old shallow parts with tests at the new interface.

## Agent skills

### Issue tracker

Issues and specs are tracked in GitHub Issues (`s0up4200/ptparchiver-go`) via `gh`. See `docs/agents/issue-tracker.md`.

### Triage labels

Default six-role triage vocabulary (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`, `needs-grilling`). See `docs/agents/triage-labels.md`.

### Domain docs

Single-context layout (`GLOSSARY.md` and `docs/adr/` at the repo root). See `docs/agents/domain.md`.

## Check

Run `go vet ./...` and `go test -race ./...` before you commit. The test job in `.github/workflows/release.yml` gates the release and Docker builds.
