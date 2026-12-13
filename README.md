# PTP Archiver Go

A Go implementation of PTP Archive Team client utility that allows you to allocate "containers" that PTP will provide neglected torrents to archive in. You cannot control what content is put in those containers. Supports qBittorrent, rTorrent, Deluge, and watchDir.

## Table of Contents

- [Installation](#installation)
  - [Downloading the binary](#downloading-the-binary)
  - [Docker Compose](#docker-compose)
  - [Homebrew](#homebrew)
  - [Building from Source](#building-from-source)
  - [Installing using Go](#installing-using-go)
- [Quick Start](#quick-start)
- [Configuration](#configuration-example)
  - [Container Settings](#container-settings-explained)
- [Space Management](#space-management)
- [Usage](#usage)
  - [Running as a Service](#running-as-a-service)

## Installation

### Downloading the binary

1. Download the binary for your operating system from the [releases page](https://github.com/s0up4200/ptparchiver-go/releases/latest).

   If you run linux x86_64, you can use the following command to download the latest release:

   ```bash
   wget $(curl -s https://api.github.com/repos/s0up4200/ptparchiver-go/releases/latest | grep download | grep linux_x86_64 | cut -d\" -f4)
   ```

2. Extract the binary to `/usr/local/bin`:

   ```bash
   sudo tar -C /usr/local/bin -xzf ptparchiver*.tar.gz
   ```

3. Verify the installation:
   ```bash
   ptparchiver --help
   ```

### Docker Compose

See [docker-compose.yml](docker-compose.yml) for an example.

```bash
docker compose up -d
```

### Homebrew

```bash
brew tap s0up4200/ptparchiver-go
brew install ptparchiver-go
```

### Building from Source

Requires Go to be installed. Get it from [here](https://go.dev/dl/).

```bash
git clone https://github.com/s0up4200/ptparchiver-go.git
cd ptparchiver-go
go build -o ptparchiver ./cmd/ptparchiver
```

### Installing using Go

Requires Go to be installed. Get it from [here](https://go.dev/dl/).

```bash
go install github.com/s0up4200/ptparchiver-go/cmd/ptparchiver@latest
```

Make sure your Go binary path is added to your system's PATH:

- For Linux/macOS, add to `~/.bashrc` or `~/.zshrc`:

  ```bash
  export PATH=$PATH:$(go env GOPATH)/bin
  ```

- For Windows, add `%USERPROFILE%\go\bin` to your system's PATH environment variable

## Quick Start

1. Initialize a config file:

```bash
ptparchiver init
```

2. Edit the generated config file (located in either current directory or `~/.config/ptparchiver-go/config.yaml`)

```bash
nano ~/.config/ptparchiver-go/config.yaml
```

3. Start archiving:

```bash
# Fetch torrents for all active containers
ptparchiver fetch

# Fetch torrents for a specific container
ptparchiver fetch container1
```

## Configuration Example

Remove or comment out any sections you don't need.

```yaml
# PTP API credentials
apiKey: your-api-key
apiUser: your-api-user
baseUrl: https://passthepopcorn.me

# Define qBittorrent clients
qbittorrent:
  qbit1:
    url: http://localhost:8080
    username: admin
    password: adminadmin
    basicUser: "" # optional HTTP basic auth
    basicPass: "" # optional HTTP basic auth

# Define rTorrent clients
rtorrent:
  rtorrent1:
    url: http://mydomain.com/rutorrent/plugins/httprpc/action.php # Remote ruTorrent XMLRPC endpoint
    basicUser: "" # Optional HTTP basic auth username
    basicPass: "" # Optional HTTP basic auth password
  rtorrent2:
    url: https://127.0.0.1/rutorrent/plugins/httprpc/action.php # Local ruTorrent XMLRPC endpoint

# Define Deluge clients
deluge:
  deluge1:
    host: localhost # Deluge daemon hostname
    port: 58846 # Deluge daemon port
    username: admin # Deluge daemon username
    password: adminadmin # Deluge daemon password

# Define archive containers
containers:
  qbit-container:
    size: 5T
    maxStalled: 5 # Only for qBittorrent and rTorrent
    category: ptp-archive
    client: qbit1
    startPaused: false # Optional, add torrents in paused state

  rtorrent-container:
    size: 5T
    maxStalled: 5 # Only for qBittorrent and rTorrent
    category: ptp-archive
    client: rtorrent1
    startPaused: false

  deluge-container:
    size: 5T
    category: ptp-archive
    client: deluge1
    startPaused: false # Optional, add torrents in paused state

  watch-container:
    size: 5T # Total storage allocation
    watchDir: /path/to/watch/directory # Directory to save .torrent files to

fetchSleep: 5 # Seconds between API requests, do not set lower than 5 unless you want to get banned
interval: 360 # Minutes between fetch attempts when running as a service (default: 6 hours)
```

### Container Settings Explained

- `size`: Total storage allocation for this container. This is used by PTP to track total allocation, not for local space management.
- `maxStalled`: When this many torrents in the container have stalled downloads (not uploads), the client will stop fetching new torrents until some complete or are removed. A download is considered stalled when it cannot progress due to no available peers. On rTorrent, every incomplete torrent in the category with a download rate of zero counts, also one that is stopped. This setting works with qBittorrent and rTorrent containers but has no effect on Deluge or watchDir containers.
- `category`: Category/label to assign to downloaded torrents (qBittorrent, rTorrent, and Deluge; ignored for watchDir containers)
- `tags`: Optional tags to assign to downloaded torrents (qBittorrent only)
- `client`: Which torrent client configuration to use for this container (required for qBittorrent, rTorrent, and Deluge containers)
- `watchDir`: Directory to save .torrent files to (required for watchDir containers). Files are named `<torrent name>.<PTP torrent ID>.torrent`. Characters that are not safe in a file name are replaced, and ptparchiver never overwrites an existing file.
- `startPaused`: Add torrents in a stopped/paused state (optional; qBittorrent, rTorrent, and Deluge; ignored for watchDir containers)
- `addPaused`: Alias for startPaused for backward compatibility

You must specify either `client` for qBittorrent/rTorrent/Deluge or `watchDir` for watch directory mode. If a container sets both, ptparchiver saves its torrents to `watchDir`.

### Space Management

For qBittorrent and Deluge containers:

- Checks available space in the client's download directory before asking PTP for a torrent
- Skips the fetch if the client reports no free space, and reports an error if the client cannot report it
- Requires enough free space for the torrent size plus a 10% buffer
- Counts the space that unfinished torrents in the client still need as used, so a fetch cannot take space that an earlier download is about to fill
- PTP assigns a torrent to the container as soon as it is fetched. If the torrent does not fit, or the client fails to add it, ptparchiver logs the PTP torrent ID and reports an error, so you can find it on PTP

For rTorrent and watchDir containers:

- No space management is performed at this time
- Your torrent client will need to handle space management
- Consider adding as paused

## Usage

```bash
# Initialize new config
ptparchiver init

# Run as a service
ptparchiver run              # Run continuously using interval from config (default: 6 hours)
ptparchiver run --interval 30  # Override config and fetch every 30 minutes

# Fetch torrents for all containers
ptparchiver fetch

# Fetch torrents for specific container
ptparchiver fetch hetzner

# Use custom config location
ptparchiver --config /path/to/config.yaml fetch

# Enable debug logging
ptparchiver --debug fetch

# Show help
ptparchiver help
```

`fetch` and `run` connect to a torrent client only when they work on a container that uses it. A client that is down fails its own containers and no others. `fetch` without a container name goes through the containers in the order of their names and exits with a non-zero code when one of them failed. The error names the failed containers.

Each log line of `fetch` and `run` holds a `mode` field with the name of the command (`mode=fetch` or `mode=run`), so the lines of a manual `fetch` can be told from the lines of the service.

### Running as a Service

The `run` command starts ptparchiver in service mode, continuously fetching torrents at a specified interval. The interval can be configured in three ways (in order of precedence):

1. Command line flag: `--interval <minutes>`
2. Config file: `interval: <minutes>`
3. Default value: 360 minutes (6 hours)

A cycle in which a container fails is logged, and the service keeps running: it connects to the client again in the next cycle. The service stops on `SIGINT` (Ctrl+C) and `SIGTERM` with exit code 0. A torrent that PTP has already assigned is added to the client before the service exits. A second signal stops it at once.

When running in Docker, you can configure the interval in your docker-compose.yml:

```yaml
services:
  ptparchiver:
    image: ghcr.io/s0up4200/ptparchiver-go:latest
    container_name: ptparchiver
    volumes:
      - ./config:/config
    command: run # Runs as a service using interval from config or by setting --interval <minutes>
```

## GitHub Stats

![Alt](https://repobeats.axiom.co/api/embed/edab0c31785de23be78e851eaeb95acf1f612e5b.svg "Repobeats analytics image")
