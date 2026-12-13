//go:build rig

package rig_test

import (
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

func qbittorrentClients() []clientCase {
	return []clientCase{qbittorrentCase(rig.QBittorrent531), qbittorrentCase(rig.QBittorrent514)}
}

func qbittorrentCase(version string) clientCase {
	return clientCase{name: "qBittorrent " + version, open: func(t testing.TB) rig.Client { return rig.QBittorrent(t, version) }}
}

func stalledClients() []clientCase {
	return append(qbittorrentClients(), rtorrentCase)
}

func freeSpaceClients() []clientCase {
	return append(qbittorrentClients(), delugeCase)
}

var (
	delugeCase   = clientCase{name: "Deluge", open: rig.Deluge}
	rtorrentCase = clientCase{name: "rTorrent", open: rig.RTorrent}
)

func containerClients() []clientCase {
	return append(qbittorrentClients(), delugeCase, rtorrentCase)
}
