package rig

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

type Client interface {
	Target() Target
	Put(torrent Torrent, placement Placement)
	Torrent(torrent Torrent) TorrentState
}

type Placement struct {
	Category    string
	Stopped     bool
	Complete    bool
	Downloading bool
}

type Target struct {
	Clients   string
	Container string
}

type TorrentState struct {
	Present     bool
	Category    string
	Tags        []string
	Paused      bool
	Complete    bool
	Downloading bool
}

func WaitForTorrent(t testing.TB, client Client, torrent Torrent) TorrentState {
	t.Helper()
	var state TorrentState
	WaitFor(t, "torrent "+torrent.Name+" in the client", func() bool {
		state = client.Torrent(torrent)
		return state.Present
	})
	return state
}

type watchDirClient struct {
	t   testing.TB
	dir string
}

func WatchDir(t testing.TB) Client {
	t.Helper()
	return &watchDirClient{t: t, dir: t.TempDir()}
}

func (c *watchDirClient) Target() Target {
	return Target{Container: "watchDir: " + QuoteYAML(c.dir)}
}

func (c *watchDirClient) Put(Torrent, Placement) {
	c.t.Helper()
	c.t.Fatal("a watch directory holds no torrent before a fetch")
}

func (c *watchDirClient) Torrent(torrent Torrent) TorrentState {
	c.t.Helper()
	saved, err := filepath.Glob(filepath.Join(c.dir, torrent.Name+".*.torrent"))
	if err != nil {
		c.t.Fatalf("list watch directory: %v", err)
	}
	for _, path := range saved {
		data, err := os.ReadFile(path)
		if err != nil {
			c.t.Fatalf("read watch file: %v", err)
		}
		if bytes.Equal(data, torrent.Data) {
			return TorrentState{Present: true}
		}
	}
	return TorrentState{}
}
