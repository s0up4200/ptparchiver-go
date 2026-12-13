package rig

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"

	qbt "github.com/autobrr/go-qbittorrent"
)

const (
	seederService   = "seeder"
	seederUser      = "abc"
	seederDir       = "/downloads/"
	seedKiBPerSec   = 8
	qbittorrentPeer = 6881
	rtorrentPeer    = 50000
)

func seedTo(t testing.TB, torrent Torrent, service string, port uint16) {
	t.Helper()
	if torrent.Payload == nil || strings.ContainsAny(torrent.Name, `/\`) {
		t.Fatalf("torrent %s can download only when it has a payload", torrent.Name)
	}
	containers.logsOnFailure(t, seederService)
	api := openQBittorrent(t, seederService).api
	ctx := t.Context()

	containers.exec(t, seederService, seederUser, torrent.Payload, "sh", "-c", `cat > "$1"`, "sh", seederDir+torrent.Name)
	t.Cleanup(func() {
		if err := api.DeleteTorrentsCtx(context.Background(), []string{torrent.InfoHash}, true); err != nil {
			t.Errorf("remove torrent %s from the seeder: %v", torrent.Name, err)
		}
	})
	options := &qbt.TorrentAddOptions{LimitUploadSpeed: seedKiBPerSec}
	if _, err := api.AddTorrentFromMemoryCtx(ctx, torrent.Data, options.Prepare()); err != nil {
		t.Fatalf("put torrent %s in the seeder: %v", torrent.Name, err)
	}
	seeding := []qbt.TorrentState{qbt.TorrentStateStalledUp, qbt.TorrentStateUploading}
	WaitFor(t, "the seeder to hold torrent "+torrent.Name+" complete", func() bool {
		found, err := api.GetTorrentsCtx(ctx, qbt.TorrentFilterOptions{Hashes: []string{torrent.InfoHash}})
		if err != nil {
			t.Fatalf("read torrent %s from the seeder: %v", torrent.Name, err)
		}
		return len(found) == 1 && slices.Contains(seeding, found[0].State)
	})

	peer := netip.AddrPortFrom(containers.networkAddress(t, service), port)
	if err := api.AddPeersForTorrentsCtx(ctx, []string{torrent.InfoHash}, []string{peer.String()}); err != nil {
		t.Fatalf("tell the seeder that %s has torrent %s: %v", service, torrent.Name, err)
	}
}
