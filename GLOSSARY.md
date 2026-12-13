# PTP Archiver

Automated torrent archival tool that requests archive assignments from PassThePopcorn and delivers them to configured torrent clients or watch directories.

## Language

**Container**:
A named archive storage allocation configured with a size limit, optional category, tags, stalled-download threshold, and one delivery target.
_Avoid_: Bucket, profile, job

**Container Target**:
The single resolved delivery destination for a container — a watch directory or one configured torrent client — computed once during configuration parsing.
_Avoid_: Client reference, destination config

**Torrent Client**:
A configured delivery target (qBittorrent, rTorrent, Deluge, or watch directory) that accepts fetched torrent payloads and may optionally report stalled downloads or free disk space.
_Avoid_: Downloader, backend, service

**PTP Source**:
The PassThePopcorn archive assignment and torrent-download endpoint that assigns and serves validated torrent files for a container.
_Avoid_: Tracker client, upstream API
