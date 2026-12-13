# Rig

The rig runs the built `ptparchiver` from start to end and checks what it did. It lives in `internal/rig`. No shipped code imports it, and it imports no package of this module: it uses ptparchiver only as a user does, through a config file, the binary, the exit code, the output, and the effects.

## Words

- **Rig**: the test harness in `internal/rig`.
- **Scenario**: a test that starts ptparchiver through the runner and asserts on its effects.
- **Fake PTP**: an HTTP server on `127.0.0.1` in the test process that answers as a scenario scripted it and logs each request.
- **Synthetic torrent**: a torrent built in code. It is private, has one tracker under `.invalid`, and is either a payload of at most 1 MiB or a declared size of at most 64 MiB with no data.

## Commands

`go test ./...` runs the scenarios that need no container: the fake PTP and a watch directory. They run on Linux, macOS, and Windows.

`PTPARCHIVER_BIN=/absolute/path/to/ptparchiver go test -count=1 ./internal/rig` runs the rig against an existing binary instead of a build of the working tree. Use it to show what another build does. The runner refuses the variable without `-count=1`, because `go test` cannot see a replaced binary and would show a cached result.

A change to any file of the module makes `go test` run the rig again: the runner reads each directory of the module before it builds.

## Parts

- **Runner** (`runner.go`): the only code that starts ptparchiver. `Fetch`, `FetchAll`, and `StartRun` are its three actions. It takes no free arguments, so it cannot run `version` or `init`. The child gets an empty home, config, and working directory, always `--config`, and proxy variables that point at a closed loopback port. `WaitFor` polls with a deadline.
- **Guard** (`config.go`): `CheckConfig` returns the only value that the runner accepts. It refuses a config unless `baseUrl`, each qBittorrent and rTorrent `url`, and each Deluge `host` hold a loopback IP literal, `apiUser` and `apiKey` are `rig.APIUser` and `rig.APIKey`, no `watchDir` is a network path, and every key is one that the guard knows. A host name, `localhost` included, is refused. A config without `baseUrl` reaches the real PTP, so a missing `baseUrl` is refused.
- **Fake PTP** (`fakeptp.go`): `Script` queues answers for a Container name: `Assign`, `AssignWithScriptVersion`, `AssignWithDownload`, `PTPError`, `PTPMessage`, and `HTTPStatus`. `Requests` and `RequestsTo` return the request log. A request with no scripted answer gets an HTTP error and fails the scenario.
- **Synthetic torrent builder** (`torrent.go`): `PayloadTorrent` and `DeclaredTorrent`. The name decides the info hash.

The answer shapes of the fake PTP come from what ptparchiver parses. They prove how the program handles these shapes, not that PTP sends them.

## Add a scenario

1. Write the test in a `_test.go` file of the package `rig_test`. It can then reach the binary only through the runner.
2. Script the fake PTP, write the config as the YAML that a user writes, and pass it through `rig.CheckConfig`. Put a path into the YAML with `rig.QuoteYAML`.
3. Start ptparchiver with one of the three actions. Use `rig.Fetch` with a Container name wherever the scenario checks an exit code.
4. Assert on effects: the request log of the fake PTP, the exit code, the files. Assert on output only for a torrent ID or a torrent name, as a substring, because the output can hold colour codes. Never assert on the wording of a message.
5. Never sleep for a fixed time. Poll with `rig.WaitFor`.
6. Prove the scenario red: make one change to the program that the scenario must catch, and run it. Name that change and show the failing run in the pull request.

A config key that can hold a host must be added to the guard before a scenario can use it, with a refusal test.
