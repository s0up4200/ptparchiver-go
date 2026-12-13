# Rig

The rig runs the built `ptparchiver` from start to end and checks what it did. It lives in `internal/rig`. No shipped code imports it, and it imports no package of this module: it uses ptparchiver only as a user does, through a config file, the binary, the exit code, the output, and the effects.

## Words

- **Rig**: the test harness in `internal/rig`.
- **Scenario**: a test that starts ptparchiver through the runner and asserts on its effects.
- **Fake PTP**: an HTTP server on `127.0.0.1` in the test process that answers as a scenario scripted it and logs each request.
- **Synthetic torrent**: a torrent built in code. It is private, has one tracker under `.invalid`, and is either a payload of at most 1 MiB or a declared size of at most 64 MiB with no data.

## Commands

`go test ./...` runs the scenarios that need no container: the fake PTP and a watch directory. They run on Linux, macOS, and Windows.

`make rig` runs every scenario. It needs Docker, and it fails when Docker does not answer. It starts each client container on first use, in a compose project of its own with host ports that Docker picks, so two runs on one machine do not collide. At the end it removes the project with its volumes, also after a failure. CI runs it on `ubuntu-latest`, and the release build and the Docker build need it.

`RIG_KEEP=1 make rig` leaves the containers running and prints the command that removes that one project. There is no command that removes every rig on the machine, because it would stop the run of another agent. A run that is killed, by the test timeout for example, also leaves its containers: the first line of the output names the project, and `docker compose -p <project> down --volumes` removes it.

`PTPARCHIVER_BIN=/absolute/path/to/ptparchiver go test -count=1 ./internal/rig` runs the rig against an existing binary instead of a build of the working tree. Use it to show what another build does. The runner refuses the variable without `-count=1`, because `go test` cannot see a replaced binary and would show a cached result.

A change to any file of the module makes `go test` run the rig again: the runner reads each directory of the module before it builds.

## Parts

- **Runner** (`runner.go`): the only code that starts ptparchiver. `Fetch`, `FetchAll`, and `StartRun` are its three actions. A started `run` is stopped with `Stop`, which kills it, or with `Terminate`, which sends `SIGTERM`, and `Wait` returns its exit code. It takes no free arguments, so it cannot run `version` or `init`. The child gets an empty home, config, and working directory, always `--config`, and proxy variables that point at a closed loopback port. `WaitFor` polls with a deadline.
- **Guard** (`config.go`): `CheckConfig` returns the only value that the runner accepts. It refuses a config unless `baseUrl`, each qBittorrent and rTorrent `url`, and each Deluge `host` hold a loopback IP literal, `apiUser` and `apiKey` are `rig.APIUser` and `rig.APIKey`, no `watchDir` is a network path, and every key is one that the guard knows. A host name, `localhost` included, is refused. A config without `baseUrl` reaches the real PTP, so a missing `baseUrl` is refused.
- **Fake PTP** (`fakeptp.go`): `Script` queues answers for a Container name: `Assign`, `AssignWithScriptVersion`, `AssignWithDownload`, `PTPError`, `PTPMessage`, and `HTTPStatus`. `After` on an answer runs a function before the answer is sent, so a scenario can act while the request is open. `Requests` and `RequestsTo` return the request log. A request with no scripted answer gets an HTTP error and fails the scenario.
- **Synthetic torrent builder** (`torrent.go`): `PayloadTorrent` and `DeclaredTorrent`. The name decides the info hash.

- **Client handle** (`client.go`, `qbittorrent.go`, `deluge.go`, `rtorrent.go`): one `Client` interface for the watch directory and each torrent client. A scenario opens a handle with `rig.WatchDir(t)`, `rig.QBittorrent(t, version)`, `rig.Deluge(t)`, or `rig.RTorrent(t)`. `rig.RTorrentThroughRuTorrent(t)` is the same rTorrent, with a `Target` that holds the ruTorrent `httprpc` URL. `Target` gives the YAML that points a Container at the client, `Put` places a torrent in the client before the fetch, started or stopped, in any category, on rTorrent also complete, and on qBittorrent and rTorrent also downloading, and `Torrent` reports the state of a torrent as one value: present, category, tags, paused, complete, downloading. A handle reads its client through the client library, called directly, never through `internal/client`. At the end of a scenario it removes every torrent from the client, and after a failure it prints the logs of the container.
- **Seeder** (`seeder.go`): a qBittorrent container that uploads a payload to the client under test. Only `Put` uses it, see "A torrent that downloads".
- **Containers** (`compose.go`, `compose.yaml`): the compose file holds every client container and the seeder. The rig starts a service on first use and publishes its port on `127.0.0.1` only. No BitTorrent port is published.

The answer shapes of the fake PTP come from what ptparchiver parses. They prove how the program handles these shapes, not that PTP sends them.

## Add a scenario

1. Write the test in a `_test.go` file of the package `rig_test`. It can then reach the binary only through the runner.
2. Script the fake PTP, write the config as the YAML that a user writes, and pass it through `rig.CheckConfig`. Put a path into the YAML with `rig.QuoteYAML`.
3. Start ptparchiver with one of the three actions. Use `rig.Fetch` with a Container name wherever the scenario checks an exit code.
4. Assert on effects: the request log of the fake PTP, the exit code, the files. Assert on output only for a torrent ID or a torrent name, as a substring, because the output can hold colour codes, or for a log field with the colour codes removed, as in `scenario_logmode_test.go`. Never assert on the wording of a message.
5. Never sleep for a fixed time. Poll with `rig.WaitFor`.
6. Prove the scenario red: make one change to the program that the scenario must catch, and run it. Name that change and show the failing run in the pull request.

A config key that can hold a host must be added to the guard before a scenario can use it, with a refusal test.

A fault that no real client shows on request, such as a status read that fails, needs a fake of that client: an HTTP server on `127.0.0.1` in the test file, as in `scenario_rtorrent_status_test.go`. Such a scenario needs no container and runs in `go test ./...`.

A scenario that needs a container goes in a file with `//go:build rig`. A handle refuses to start a container without that tag, so `go test ./...` never starts one. Container scenarios share one container for each client and run one after the other, so they do not call `t.Parallel`. A torrent takes its name from the scenario (`declaredTorrent`), so two scenarios never add the same info hash. Poll for the state that the scenario expects (`waitForState`): a client can answer an add before it has the torrent, and it sets some fields a moment later.

## A torrent that downloads

`client.Put(torrent, rig.Placement{Downloading: true})` returns when the client downloads the torrent. The torrent needs a payload (`PayloadTorrent`), and a payload of 1 MiB downloads for about two minutes.

- The handle adds the torrent to the client, started. It writes the payload into the seeder, adds the torrent there, and waits until the seeder holds it complete.
- The seeder gets the address of the client on the compose network with the add-peers call of qBittorrent, and connects to it. No tracker takes part, and the call also works for a private torrent.
- The seeder uploads the torrent at 8 KiB/s, so the client reports a steady rate: qBittorrent shows the torrent as `downloading`, and rTorrent reports a download rate above zero.
- After the fetch, assert that `Torrent` still reports `Downloading`. A torrent that finished or lost its peer proves nothing about the fetch.
- At the end of the scenario the handle removes the torrent and its payload from the seeder.

## Known-bug scenarios

A scenario that shows an open bug stays in the suite. Its name starts with `TestKnownBug` and the number of the issue, and its first line is `rig.KnownBug(t, <issue>)`, which skips it. `RIG_KNOWN_BUGS=1 make rig` runs these scenarios too, and each one fails until its bug is fixed. The fix removes the `rig.KnownBug` line and the `KnownBug<issue>` part of the name, and the scenario then proves the fix.

## Add a client

1. Add the service to `compose.yaml`: an image pinned to a full version tag, the port on `"127.0.0.1::<port>"`, the download directory as a 64 MiB tmpfs, and the settings as an inline `configs` entry. Mount nothing from the host, so nothing is written into the checkout and no file of another user is left behind.
2. Start from a known login, with DHT, PeX, LSD, and queueing off.
3. Write the adapter next to `qbittorrent.go`. It implements `Client`, waits for the client by polling, and reads it through the client library that `go.mod` already holds.
4. Add the client to the lists in `clients_rig_test.go`, so the scenarios shared by every client run on it.
5. Write its traps down below.

## Pins

The images are pinned to full version tags, and Dependabot does not watch the compose file. Raise a pin by hand when a new release of the client is out and users install it, and run `make rig` on the change. A pin that exists to show the behaviour of an old release stays.

| Service | Image | Why this version |
|---|---|---|
| `qbittorrent-5.3.1` | `lscr.io/linuxserver/qbittorrent:5.3.1_v2.1.3-ls492` | The newest release when the rig was built. |
| `qbittorrent-5.1.4` | `lscr.io/linuxserver/qbittorrent:5.1.4-r3-ls453` | The last release that answers a refused add with `200` and the text `Fails.`. From 5.2.0 the answer is HTTP 409. This pin stays as long as ptparchiver supports that answer. |
| `seeder` | `lscr.io/linuxserver/qbittorrent:5.3.1_v2.1.3-ls492` | The image of `qbittorrent-5.3.1`, so the rig pulls nothing more. Raise both pins together. |
| `deluge-2.2.0` | `lscr.io/linuxserver/deluge:2.2.0-ls388` | The newest release when the rig was built. |
| `rtorrent-0.16.28` | `crazymax/rtorrent-rutorrent:5.3.25-0.16.28` | rTorrent 0.16.28 with ruTorrent 5.3.25, the newest release when the rig was built. go-rtorrent tests itself against this image. |

## qBittorrent traps

- The WebUI keys sit under `[Preferences]` in the config, with no `Meta\MigrationVersion` key. qBittorrent 5.3 moved them to their own section and migrates the old place only when that key is absent, so this form works before and after 5.3.
- Host-header validation and CSRF protection are off, because the host port differs from the port in the container.
- `WebUI\Password_PBKDF2` holds the hash of the password `adminadmin`. With a hash in the file, qBittorrent prints no temporary password.
- From 5.2 an add can be answered as pending, before the client has the torrent. Poll for the torrent after a fetch.
- A torrent with no data, no peers, and a dead tracker shows as `stalledDL` when queueing is off. For up to a second after the add, a started and a stopped torrent both show as `checkingResumeData`. The handle waits until that state is over, so a state it returns is settled.
- `Put` returns when a started torrent shows as `stalledDL` and a stopped one as `stoppedDL`, so the fetch that follows sees the state that the scenario asked for.
- Both qBittorrent services share one setup in the compose file (`x-qbittorrent`). Every qBittorrent scenario runs on both versions.
- The download directory holds 64 MiB. A torrent that was added and not downloaded uses none of it, so the free space stays at 64 MiB until data arrives.
- The config file is copied into the container with mode 0644. The default mode is read-only, and qBittorrent writes its settings to this file.
- `Connection\ResolvePeerCountries=false` stops the download of the GeoIP database at start.
- `Session\Port=6881` fixes the port that the seeder connects to. Without it qBittorrent picks a port at its first start.
- `Session\BTProtocol=TCP` turns µTP off. The seeder otherwise tries µTP first, and rTorrent does not answer it, so the transfer starts seconds later.

## Deluge traps

- The daemon listens on localhost only until `allow_remote` is true in `core.conf`.
- `core.conf` is two JSON objects in a row: the header `{"file": 1, "format": 1}`, then the settings. Deluge fills in each setting that the file leaves out.
- The auth file takes `user:password:10`, where 10 is the admin level. The daemon adds a `localclient` line at start, so the file must be writable.
- `"enabled_plugins": ["Label"]` turns the Label plugin on at start. ptparchiver sets the label in a second call after the add, so a scenario polls for the label.
- `"auto_managed": false` keeps a new torrent out of the queue. A started torrent with no data and no peers then shows as `Downloading`.
- Deluge adds every torrent paused and starts it after. It reports the start only once it has handled the alert for it, so a torrent that was just added started can read as `Paused`. The handle does not trust a `Paused` reading at once: it adds a started witness torrent, waits until that one no longer reads as `Paused`, removes it, and reads again. Deluge handles its alerts in order, so every earlier add has started by then.
- The witness is in the client for a moment, so do not read a stopped torrent from the handle while ptparchiver runs.
- The free space that Deluge reports is that of `download_location`, the 64 MiB tmpfs.
- Deluge 1.x has no container: the only image is from 2019. The fallback from the v2 to the v1 protocol stays with the unit tests.
- The handle opens one connection for each scenario and closes it at the end.
- The daemon reaches the internet at its start: its log shows the public address of the machine, although DHT, LSD, UPnP, and NAT-PMP are off (issue #80).

## rTorrent traps

- The image serves XML-RPC on port 8000 and ruTorrent on port 8080, both without a login. The rig publishes them on `127.0.0.1` only.
- rTorrent closes each incomplete torrent while the disk has too little free space, first a few seconds after its start and then every minute. A closed torrent shows `Low diskspace.`, keeps `d.state` 1, and takes no peer. The `.rtorrent.rc` of the image sets the limit to 1000 MiB, and rTorrent itself has a schedule named `low_diskspace` with 500 MiB. The 64 MiB tmpfs is always below both. The rig mounts its own `.rtorrent.rc` in place of that of the image. It removes the schedule of rTorrent and turns DHT and PeX off.
- Port 8000 answers 502 to a request without `Content-Type: text/xml`. go-rtorrent sets it, and `curl --data` does not.
- ruTorrent passes a call through `plugins/httprpc/action.php` to rTorrent as untrusted, and rTorrent refuses some calls on such a connection, `system.hostname` among them. ptparchiver checks the connection with that call (issue #77).
- `d.state` is 1 for a started torrent and 0 for a stopped one. A started torrent without data stays open and active, and its message is a tracker error, because the tracker host does not resolve.
- The retrackers plugin of ruTorrent stops each new torrent and starts it again from a background script, so a torrent that was added started reads as stopped for a moment. ruTorrent loads its plugins into rTorrent about ten seconds after the container starts, so the first scenarios do not show it. The rig removes the plugin with `RU_REMOVE_CORE_PLUGINS`.
- rTorrent reports the info hash in upper case.
- For a complete torrent, the handle writes the payload into `/downloads/temp`, the default directory, as the user `rtorrent`, and then adds the torrent started. rTorrent checks the hash at the start. It does not check a stopped torrent, so a stopped torrent is never complete.
- `d.erase` removes the torrent and leaves its data. The handle removes the payload that it wrote.
- rTorrent listens for peers on port 50000 (`RT_INC_PORT`), the port that the seeder connects to. rTorrent 0.16.28 has no `d.add_peer` command, so the client cannot be told the address of the seeder.
- ptparchiver reads no free space from rTorrent, so the free-space scenarios do not run on it.
