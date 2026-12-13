package rig_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

type clientCase struct {
	name string
	open func(testing.TB) rig.Client
}

var watchDirCase = clientCase{name: "watch directory", open: rig.WatchDir}

func clientConfig(t *testing.T, ptp *rig.FakePTP, client rig.Client, settings ...string) rig.Config {
	t.Helper()
	target := client.Target()
	var yaml strings.Builder
	fmt.Fprintf(&yaml, "apiUser: %s\napiKey: %s\nbaseUrl: %s\nfetchSleep: 0\n%s", rig.APIUser, rig.APIKey, ptp.URL(), target.Clients)
	fmt.Fprintf(&yaml, "containers:\n  films:\n    size: 5T\n    %s\n", target.Container)
	for _, setting := range settings {
		fmt.Fprintf(&yaml, "    %s\n", setting)
	}
	cfg, err := rig.CheckConfig(yaml.String())
	if err != nil {
		t.Fatalf("CheckConfig: %v", err)
	}
	return cfg
}

func declaredTorrent(t *testing.T, size int64) rig.Torrent {
	t.Helper()
	return declaredTorrentCalled(t, "fetched", size)
}

func declaredTorrentCalled(t *testing.T, label string, size int64) rig.Torrent {
	t.Helper()
	name := strings.Map(func(r rune) rune {
		if r == '/' || r == ' ' || r == '_' {
			return '.'
		}
		return r
	}, t.Name()+"."+label)
	torrent, err := rig.DeclaredTorrent(name, size)
	if err != nil {
		t.Fatalf("DeclaredTorrent: %v", err)
	}
	return torrent
}

func waitForState(t *testing.T, client rig.Client, torrent rig.Torrent, what string, reached func(rig.TorrentState) bool) rig.TorrentState {
	t.Helper()
	var state rig.TorrentState
	defer func() {
		if t.Failed() {
			t.Logf("last state of %s: %+v", torrent.Name, state)
		}
	}()
	rig.WaitFor(t, what, func() bool {
		state = client.Torrent(torrent)
		return reached(state)
	})
	return state
}

func fetchInto(t *testing.T, client rig.Client, torrent rig.Torrent, settings ...string) rig.Result {
	t.Helper()
	ptp := rig.NewFakePTP(t)
	ptp.Script("films", rig.Assign("4242", torrent))
	return rig.Fetch(t, clientConfig(t, ptp, client, settings...), "films")
}
