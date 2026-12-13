//go:build rig

package rig_test

import (
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

func qbittorrentClients() []clientCase {
	return []clientCase{
		{name: "qBittorrent " + rig.QBittorrent531, open: func(t testing.TB) rig.Client { return rig.QBittorrent(t, rig.QBittorrent531) }},
	}
}

func containerClients() []clientCase {
	return qbittorrentClients()
}
