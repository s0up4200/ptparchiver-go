package rig

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	rtorrent "github.com/autobrr/go-rtorrent"
)

const (
	rtorrentService     = "rtorrent-0.16.28"
	rtorrentRPCPort     = 8000
	rtorrentWebPort     = 8080
	rtorrentUser        = "rtorrent"
	rtorrentDownloadDir = "/downloads/temp/"
)

type rtorrentClient struct {
	t   testing.TB
	url string
	api *rtorrent.Client
}

func RTorrent(t testing.TB) Client {
	t.Helper()
	return openRTorrent(t)
}

func RTorrentThroughRuTorrent(t testing.TB) Client {
	t.Helper()
	client := openRTorrent(t)
	client.url = fmt.Sprintf("http://%s/plugins/httprpc/action.php", containers.hostAddress(t, rtorrentService, rtorrentWebPort))
	return client
}

func openRTorrent(t testing.TB) *rtorrentClient {
	t.Helper()
	containers.logsOnFailure(t, rtorrentService)
	url := fmt.Sprintf("http://%s/RPC2", containers.hostAddress(t, rtorrentService, rtorrentRPCPort))
	api := rtorrent.NewClient(rtorrent.Config{Addr: url})
	WaitFor(t, "the XML-RPC of "+rtorrentService, func() bool {
		_, err := api.Name(t.Context())
		return err == nil
	})
	t.Cleanup(func() {
		held, err := api.GetTorrents(context.Background(), rtorrent.ViewMain)
		for _, torrent := range held {
			err = errors.Join(err, api.Delete(context.Background(), torrent))
		}
		if err != nil {
			t.Errorf("remove the torrents from %s: %v", rtorrentService, err)
		}
	})
	return &rtorrentClient{t: t, url: url, api: api}
}

func (c *rtorrentClient) Target() Target {
	return Target{
		Clients:   fmt.Sprintf("rtorrent:\n  rig:\n    url: %s\n", c.url),
		Container: "client: rig",
	}
}

func (c *rtorrentClient) Put(torrent Torrent, placement Placement) {
	c.t.Helper()
	ctx := c.t.Context()
	if placement.Downloading && (placement.Stopped || placement.Complete) {
		c.t.Fatalf("torrent %s can download only when it is started and not complete", torrent.Name)
	}
	if placement.Complete {
		if placement.Stopped || torrent.Payload == nil || strings.ContainsAny(torrent.Name, `/\`) {
			c.t.Fatalf("rTorrent can hold torrent %s complete only when it is started and has a payload", torrent.Name)
		}
		path := rtorrentDownloadDir + torrent.Name
		containers.exec(c.t, rtorrentService, rtorrentUser, torrent.Payload, "sh", "-c", `cat > "$1"`, "sh", path)
		c.t.Cleanup(func() { containers.exec(c.t, rtorrentService, rtorrentUser, nil, "rm", "-f", path) })
	}

	var label []*rtorrent.FieldValue
	if placement.Category != "" {
		label = append(label, rtorrent.DLabel.SetValue(placement.Category))
	}
	add := c.api.AddTorrent
	if placement.Stopped {
		add = c.api.AddTorrentStopped
	}
	if err := add(ctx, torrent.Data, label...); err != nil {
		c.t.Fatalf("put torrent %s in rTorrent: %v", torrent.Name, err)
	}
	WaitFor(c.t, "torrent "+torrent.Name+" in rTorrent", func() bool {
		state := c.Torrent(torrent)
		return state.Present && state.Paused == placement.Stopped && state.Complete == placement.Complete
	})
	if placement.Downloading {
		seedTo(c.t, torrent, rtorrentService, rtorrentPeer)
		WaitFor(c.t, "torrent "+torrent.Name+" to download in rTorrent", func() bool {
			return c.Torrent(torrent).Downloading
		})
	}
}

func (c *rtorrentClient) Torrent(torrent Torrent) TorrentState {
	c.t.Helper()
	ctx := c.t.Context()
	held, err := c.api.GetTorrents(ctx, rtorrent.ViewMain)
	if err != nil {
		c.t.Fatalf("read the torrents of rTorrent: %v", err)
	}
	for _, found := range held {
		if !strings.EqualFold(found.Hash, torrent.InfoHash) {
			continue
		}
		state, err := c.api.State(ctx, found)
		if err != nil {
			c.t.Fatalf("read the state of torrent %s from rTorrent: %v", torrent.Name, err)
		}
		status, err := c.api.GetStatus(ctx, found)
		if err != nil {
			c.t.Fatalf("read the rates of torrent %s from rTorrent: %v", torrent.Name, err)
		}
		return TorrentState{
			Present:     true,
			Category:    found.Label,
			Paused:      state == 0,
			Complete:    found.Completed,
			Downloading: !found.Completed && status.DownRate > 0,
		}
	}
	return TorrentState{}
}
