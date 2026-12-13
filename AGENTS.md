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

## Rig

The rig in `internal/rig` runs the built `ptparchiver` against a fake PTP, a watch directory, and throwaway torrent clients in Docker, and checks what it did. `go test ./...` runs its scenarios that need no container, and `make rig` runs every scenario. See `docs/agents/rig.md`.

- The rig reaches loopback addresses only. Start ptparchiver in a test only through the rig runner, which refuses a config that names any other host.
- A change to what ptparchiver sends to PTP or to a Torrent Client, or to how it reads their answers, comes with a scenario that fails without the change.

## Check

Run `go vet ./...` and `go test -race ./...` before you commit. For a change that touches a Torrent Client or PTP, also run `go vet -tags rig ./...` and `make rig`, which needs Docker. The test job and the rig job in `.github/workflows/release.yml` gate the release and Docker builds.
