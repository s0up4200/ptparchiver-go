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
	return qbittorrentClients()
}

func freeSpaceClients() []clientCase {
	return qbittorrentClients()
}

func containerClients() []clientCase {
	return qbittorrentClients()
}
