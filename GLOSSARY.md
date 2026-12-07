# PTP Archiver

Automated torrent archival tool that requests archive assignments from PassThePopcorn and delivers them to configured torrent clients or watch directories.

## Language

**Container**:
A named archive storage allocation configured with a size limit, optional category, tags, stalled-download threshold, and one delivery target.
_Avoid_: Bucket, profile, job

**Torrent Client**:
A configured delivery target (qBittorrent, rTorrent, Deluge, or watch directory) that accepts fetched torrent payloads and may optionally report stalled downloads or free disk space.
_Avoid_: Downloader, backend, service
