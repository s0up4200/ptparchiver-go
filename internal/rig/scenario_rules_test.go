//go:build rig

package rig_test

import (
	"strings"
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

const mebibyte = 1 << 20

func TestFetchSendsNoRequestToPTPAtMaxStalled(t *testing.T) {
	for _, tt := range stalledClients() {
		t.Run(tt.name, func(t *testing.T) {
			client := tt.open(t)
			client.Put(declaredTorrentCalled(t, "stalled-1", mebibyte), rig.Placement{Category: "rig-stalled"})
			client.Put(declaredTorrentCalled(t, "stalled-2", mebibyte), rig.Placement{Category: "rig-stalled"})
			ptp := rig.NewFakePTP(t)

			result := rig.Fetch(t, clientConfig(t, ptp, client, "category: rig-stalled", "maxStalled: 2"), "films")

			if result.ExitCode != 0 {
				t.Errorf("exit code = %d, want 0", result.ExitCode)
			}
			if requests := ptp.Requests(); len(requests) != 0 {
				t.Errorf("PTP got %d requests, want none", len(requests))
			}
		})
	}
}

func TestFetchGoesOnBelowMaxStalled(t *testing.T) {
	for _, tt := range stalledClients() {
		t.Run(tt.name+"/one stalled torrent less than maxStalled", func(t *testing.T) {
			client := tt.open(t)
			client.Put(declaredTorrentCalled(t, "stalled", mebibyte), rig.Placement{Category: "rig-stalled"})

			assertFetchAdds(t, client, "category: rig-stalled", "maxStalled: 2")
		})
		t.Run(tt.name+"/a stalled torrent in another category does not count", func(t *testing.T) {
			client := tt.open(t)
			client.Put(declaredTorrentCalled(t, "stalled", mebibyte), rig.Placement{Category: "rig-stalled"})
			client.Put(declaredTorrentCalled(t, "elsewhere", mebibyte), rig.Placement{Category: "rig-other"})

			assertFetchAdds(t, client, "category: rig-stalled", "maxStalled: 2")
		})
	}
	for _, tt := range qbittorrentClients() {
		t.Run(tt.name+"/a stopped torrent does not count", func(t *testing.T) {
			client := tt.open(t)
			client.Put(declaredTorrentCalled(t, "stalled", mebibyte), rig.Placement{Category: "rig-stalled"})
			client.Put(declaredTorrentCalled(t, "stopped", mebibyte), rig.Placement{Category: "rig-stalled", Stopped: true})

			assertFetchAdds(t, client, "category: rig-stalled", "maxStalled: 2")
		})
		t.Run(tt.name+"/a downloading torrent does not count", func(t *testing.T) {
			assertFetchGoesOnWhileATorrentDownloads(t, tt.open(t))
		})
	}
	t.Run("rTorrent/a complete torrent does not count", func(t *testing.T) {
		client := rig.RTorrent(t)
		client.Put(declaredTorrentCalled(t, "stalled", mebibyte), rig.Placement{Category: "rig-stalled"})
		complete := payloadTorrent(t, "TestFetchGoesOnBelowMaxStalled.rTorrent.complete", 256<<10)
		client.Put(complete, rig.Placement{Category: "rig-stalled", Complete: true})

		assertFetchAdds(t, client, "category: rig-stalled", "maxStalled: 2")
	})
}

func TestKnownBug54FetchGoesOnWhileATorrentDownloadsInRTorrent(t *testing.T) {
	rig.KnownBug(t, 54)

	assertFetchGoesOnWhileATorrentDownloads(t, rig.RTorrent(t))
}

func assertFetchGoesOnWhileATorrentDownloads(t *testing.T, client rig.Client) {
	t.Helper()
	client.Put(declaredTorrentCalled(t, "stalled", mebibyte), rig.Placement{Category: "rig-stalled"})
	downloading := payloadTorrent(t, strings.ReplaceAll(t.Name(), "/", ".")+".downloading", rig.MaxPayloadSize)
	client.Put(downloading, rig.Placement{Category: "rig-stalled", Downloading: true})
	ptp := rig.NewFakePTP(t)
	ptp.Script("films", rig.Assign("4242", declaredTorrent(t, mebibyte)))

	result := rig.Fetch(t, clientConfig(t, ptp, client, "category: rig-stalled", "maxStalled: 2"), "films")

	if result.ExitCode != 0 {
		t.Errorf("exit code = %d, want 0", result.ExitCode)
	}
	if fetches := ptp.RequestsTo("/archive.php"); len(fetches) != 1 {
		t.Errorf("PTP got %d fetch requests, want 1", len(fetches))
	}
	if !client.Torrent(downloading).Downloading {
		t.Error("the torrent no longer downloads, so the fetch did not meet a downloading torrent")
	}
}

func TestKnownBug77FetchThroughTheRuTorrentHTTPRPCURLAddsTheTorrent(t *testing.T) {
	rig.KnownBug(t, 77)
	client := rig.RTorrentThroughRuTorrent(t)

	assertFetchAdds(t, client)
}

func assertFetchAdds(t *testing.T, client rig.Client, settings ...string) {
	t.Helper()
	torrent := declaredTorrent(t, mebibyte)
	result := fetchInto(t, client, torrent, settings...)
	if result.ExitCode != 0 {
		t.Fatalf("exit code = %d, want 0", result.ExitCode)
	}
	rig.WaitForTorrent(t, client, torrent)
}

func TestFetchAddsATorrentThatFitsInTheFreeSpace(t *testing.T) {
	for _, tt := range freeSpaceClients() {
		t.Run(tt.name, func(t *testing.T) {
			client := tt.open(t)
			torrent := declaredTorrent(t, 40*mebibyte)

			result := fetchInto(t, client, torrent)

			if result.ExitCode != 0 {
				t.Fatalf("exit code = %d, want 0", result.ExitCode)
			}
			rig.WaitForTorrent(t, client, torrent)
		})
	}
}

func TestFetchRefusesATorrentWithinTenPercentOfTheFreeSpace(t *testing.T) {
	for _, tt := range freeSpaceClients() {
		t.Run(tt.name, func(t *testing.T) {
			client := tt.open(t)
			torrent := declaredTorrent(t, 60*mebibyte)

			result := fetchInto(t, client, torrent)

			assertRefused(t, client, torrent, result)
		})
	}
}

func assertRefused(t *testing.T, client rig.Client, torrent rig.Torrent, result rig.Result) {
	t.Helper()
	if result.ExitCode == 0 {
		t.Error("exit code = 0, want an error")
	}
	if !strings.Contains(result.Output, "4242") {
		t.Error("output does not name torrent 4242")
	}
	if client.Torrent(torrent).Present {
		t.Error("the client has the torrent, want it refused")
	}
}

func TestFetchOfATorrentTheClientAlreadyHasIsAnError(t *testing.T) {
	for _, tt := range qbittorrentClients() {
		t.Run(tt.name, func(t *testing.T) {
			client := tt.open(t)
			torrent := declaredTorrent(t, mebibyte)
			client.Put(torrent, rig.Placement{})

			result := fetchInto(t, client, torrent)

			if result.ExitCode == 0 {
				t.Error("exit code = 0, want an error")
			}
		})
	}
}

func TestFetchRefusesATorrentThatOnlyFitsWhileAnotherIsNotDownloaded(t *testing.T) {
	for _, tt := range freeSpaceClients() {
		t.Run(tt.name, func(t *testing.T) {
			client := tt.open(t)
			client.Put(declaredTorrentCalled(t, "not-downloaded", 40*mebibyte), rig.Placement{})
			torrent := declaredTorrent(t, 40*mebibyte)

			result := fetchInto(t, client, torrent)

			assertRefused(t, client, torrent, result)
		})
	}
}
