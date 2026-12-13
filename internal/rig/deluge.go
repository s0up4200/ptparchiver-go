package rig

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"slices"
	"testing"
	"time"

	delugeclient "github.com/autobrr/go-deluge"
)

const (
	delugeService  = "deluge-2.2.0"
	delugeUser     = "rig"
	delugePassword = "rig"
	delugePort     = 58846
)

type delugeClient struct {
	t    testing.TB
	port uint16
	api  *delugeclient.ClientV2
}

func Deluge(t testing.TB) Client {
	t.Helper()
	containers.logsOnFailure(t, delugeService)
	client := &delugeClient{t: t, port: containers.hostAddress(t, delugeService, delugePort).Port()}
	WaitFor(t, "the daemon login of "+delugeService, func() bool {
		api := delugeclient.NewV2(delugeclient.Settings{
			Hostname:         "127.0.0.1",
			Port:             uint(client.port),
			Login:            delugeUser,
			Password:         delugePassword,
			ReadWriteTimeout: 30 * time.Second,
		})
		if err := api.Connect(t.Context()); err != nil {
			api.Close()
			return false
		}
		client.api = api
		return true
	})
	t.Cleanup(func() {
		defer client.api.Close()
		ids, err := client.api.SessionState(context.Background())
		if err == nil && len(ids) > 0 {
			_, err = client.api.RemoveTorrents(context.Background(), ids, true)
		}
		if err != nil {
			t.Errorf("remove the torrents from %s: %v", delugeService, err)
		}
	})
	return client
}

func (c *delugeClient) Target() Target {
	return Target{
		Clients: fmt.Sprintf("deluge:\n  rig:\n    host: 127.0.0.1\n    port: %d\n    username: %s\n    password: %s\n",
			c.port, delugeUser, delugePassword),
		Container: "client: rig",
	}
}

func (c *delugeClient) Put(torrent Torrent, placement Placement) {
	c.t.Helper()
	if placement.Complete || placement.Downloading {
		c.t.Fatalf("the Deluge handle cannot hold torrent %s complete or downloading", torrent.Name)
	}
	ctx := c.t.Context()
	options := &delugeclient.Options{AddPaused: new(placement.Stopped)}
	if _, err := c.api.AddTorrentFile(ctx, torrent.Name+".torrent", base64.StdEncoding.EncodeToString(torrent.Data), options); err != nil {
		c.t.Fatalf("put torrent %s in Deluge: %v", torrent.Name, err)
	}
	if placement.Category != "" {
		labels, err := c.labels().GetLabels(ctx)
		if err == nil && !slices.Contains(labels, placement.Category) {
			err = c.labels().AddLabel(ctx, placement.Category)
		}
		if err == nil {
			err = c.labels().SetTorrentLabel(ctx, torrent.InfoHash, placement.Category)
		}
		if err != nil {
			c.t.Fatalf("label torrent %s in Deluge: %v", torrent.Name, err)
		}
	}
	WaitFor(c.t, "torrent "+torrent.Name+" in Deluge", func() bool {
		state := c.Torrent(torrent)
		return state.Present && state.Paused == placement.Stopped
	})
}

func (c *delugeClient) Torrent(torrent Torrent) TorrentState {
	c.t.Helper()
	status := c.loaded(torrent)
	if status != nil && status.State == string(delugeclient.StatePaused) {
		c.waitForEarlierAddsToStart()
		status = c.loaded(torrent)
	}
	if status == nil {
		return TorrentState{}
	}

	label, err := c.labels().GetTorrentLabel(torrent.InfoHash)
	if err != nil {
		c.t.Fatalf("read the label of torrent %s from Deluge: %v", torrent.Name, err)
	}
	return TorrentState{
		Present:  true,
		Category: label,
		Paused:   status.State == string(delugeclient.StatePaused),
		Complete: status.IsFinished,
	}
}

func (c *delugeClient) loaded(torrent Torrent) *delugeclient.TorrentStatus {
	c.t.Helper()
	var status *delugeclient.TorrentStatus
	WaitFor(c.t, "Deluge to load torrent "+torrent.Name, func() bool {
		status = c.status(torrent)
		loading := []string{string(delugeclient.StateChecking), string(delugeclient.StateAllocating)}
		return status == nil || !slices.Contains(loading, status.State)
	})
	return status
}

func (c *delugeClient) status(torrent Torrent) *delugeclient.TorrentStatus {
	c.t.Helper()
	found, err := c.api.TorrentsStatus(c.t.Context(), delugeclient.StateUnspecified, []string{torrent.InfoHash})
	if err != nil {
		c.t.Fatalf("read torrent %s from Deluge: %v", torrent.Name, err)
	}
	return found[torrent.InfoHash]
}

func (c *delugeClient) waitForEarlierAddsToStart() {
	c.t.Helper()
	ctx := c.t.Context()
	witness, err := DeclaredTorrent("rig.witness."+rand.Text(), 1<<20)
	if err != nil {
		c.t.Fatalf("make the witness torrent: %v", err)
	}
	options := &delugeclient.Options{AddPaused: new(false)}
	if _, err := c.api.AddTorrentFile(ctx, witness.Name+".torrent", base64.StdEncoding.EncodeToString(witness.Data), options); err != nil {
		c.t.Fatalf("put the witness torrent in Deluge: %v", err)
	}
	WaitFor(c.t, "Deluge to start the witness torrent", func() bool {
		status := c.status(witness)
		return status != nil && status.State != string(delugeclient.StatePaused)
	})
	if _, err := c.api.RemoveTorrents(ctx, []string{witness.InfoHash}, true); err != nil {
		c.t.Fatalf("remove the witness torrent from Deluge: %v", err)
	}
}

func (c *delugeClient) labels() *delugeclient.LabelPlugin {
	c.t.Helper()
	plugin, err := c.api.LabelPlugin(c.t.Context())
	if err != nil || plugin == nil {
		c.t.Fatalf("the Label plugin of Deluge is not on: %v", err)
	}
	return plugin
}
