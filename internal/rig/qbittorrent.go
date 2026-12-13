package rig

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	qbt "github.com/autobrr/go-qbittorrent"
)

const (
	QBittorrent531 = "5.3.1"
	QBittorrent514 = "5.1.4"

	qbittorrentUser     = "admin"
	qbittorrentPassword = "adminadmin"
	qbittorrentPort     = 8080
)

var qbittorrentAPIs struct {
	mu   sync.Mutex
	open map[string]*qbittorrentAPI
}

type qbittorrentAPI struct {
	url string
	api *qbt.Client
}

type qbittorrentClient struct {
	t       testing.TB
	service string
	*qbittorrentAPI
}

func QBittorrent(t testing.TB, version string) Client {
	t.Helper()
	service := "qbittorrent-" + version
	containers.logsOnFailure(t, service)
	client := &qbittorrentClient{t: t, service: service, qbittorrentAPI: openQBittorrent(t, service)}
	t.Cleanup(func() {
		if err := client.api.DeleteTorrentsCtx(context.Background(), []string{"all"}, true); err != nil {
			t.Errorf("remove the torrents from %s: %v", service, err)
		}
	})
	return client
}

func openQBittorrent(t testing.TB, service string) *qbittorrentAPI {
	t.Helper()
	qbittorrentAPIs.mu.Lock()
	defer qbittorrentAPIs.mu.Unlock()
	if opened, ok := qbittorrentAPIs.open[service]; ok {
		return opened
	}

	opened := &qbittorrentAPI{url: "http://" + containers.hostAddress(t, service, qbittorrentPort).String()}
	opened.api = qbt.NewClient(qbt.Config{Host: opened.url, Username: qbittorrentUser, Password: qbittorrentPassword})
	WaitFor(t, "the WebUI login of "+service, func() bool {
		return opened.api.LoginCtx(t.Context()) == nil
	})
	if qbittorrentAPIs.open == nil {
		qbittorrentAPIs.open = make(map[string]*qbittorrentAPI)
	}
	qbittorrentAPIs.open[service] = opened
	return opened
}

func (c *qbittorrentClient) Target() Target {
	return Target{
		Clients: fmt.Sprintf("qbittorrent:\n  rig:\n    url: %s\n    username: %s\n    password: %s\n",
			c.url, qbittorrentUser, qbittorrentPassword),
		Container: "client: rig",
	}
}

func (c *qbittorrentClient) Put(torrent Torrent, placement Placement) {
	c.t.Helper()
	if placement.Complete {
		c.t.Fatalf("the qBittorrent handle cannot hold torrent %s complete", torrent.Name)
	}
	if placement.Downloading && placement.Stopped {
		c.t.Fatalf("torrent %s cannot download while it is stopped", torrent.Name)
	}
	options := &qbt.TorrentAddOptions{Paused: placement.Stopped, Category: placement.Category}
	if _, err := c.api.AddTorrentFromMemoryCtx(c.t.Context(), torrent.Data, options.Prepare()); err != nil {
		c.t.Fatalf("put torrent %s in qBittorrent: %v", torrent.Name, err)
	}
	settled := qbt.TorrentStateStalledDl
	if placement.Stopped {
		settled = qbt.TorrentStateStoppedDl
	}
	WaitFor(c.t, fmt.Sprintf("torrent %s as %s in qBittorrent", torrent.Name, settled), func() bool {
		found, err := c.api.GetTorrentsCtx(c.t.Context(), qbt.TorrentFilterOptions{Hashes: []string{torrent.InfoHash}})
		if err != nil {
			c.t.Fatalf("read torrent %s from qBittorrent: %v", torrent.Name, err)
		}
		return len(found) == 1 && found[0].State == settled
	})
	if placement.Downloading {
		seedTo(c.t, torrent, c.service, qbittorrentPeer)
		WaitFor(c.t, "torrent "+torrent.Name+" to download in qBittorrent", func() bool {
			return c.Torrent(torrent).Downloading
		})
	}
}

func (c *qbittorrentClient) Torrent(torrent Torrent) TorrentState {
	c.t.Helper()
	var found []qbt.Torrent
	WaitFor(c.t, "qBittorrent to load torrent "+torrent.Name, func() bool {
		var err error
		found, err = c.api.GetTorrentsCtx(c.t.Context(), qbt.TorrentFilterOptions{Hashes: []string{torrent.InfoHash}})
		if err != nil {
			c.t.Fatalf("read torrent %s from qBittorrent: %v", torrent.Name, err)
		}
		return len(found) == 0 || found[0].State != qbt.TorrentStateCheckingResumeData
	})
	if len(found) == 0 {
		return TorrentState{}
	}

	var tags []string
	for tag := range strings.SplitSeq(found[0].Tags, ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	slices.Sort(tags)
	stopped := []qbt.TorrentState{qbt.TorrentStatePausedDl, qbt.TorrentStateStoppedDl, qbt.TorrentStatePausedUp, qbt.TorrentStateStoppedUp}
	return TorrentState{
		Present:     true,
		Category:    found[0].Category,
		Tags:        tags,
		Paused:      slices.Contains(stopped, found[0].State),
		Complete:    found[0].AmountLeft == 0,
		Downloading: found[0].State == qbt.TorrentStateDownloading,
	}
}
