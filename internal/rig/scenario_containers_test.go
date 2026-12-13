//go:build rig

package rig_test

import (
	"slices"
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

func TestFetchAddsTheTorrentWithTheCategoryOfTheContainer(t *testing.T) {
	for _, tt := range containerClients() {
		t.Run(tt.name, func(t *testing.T) {
			client := tt.open(t)
			torrent := declaredTorrent(t, 1<<20)

			result := fetchInto(t, client, torrent, "category: rig-archive")

			if result.ExitCode != 0 {
				t.Fatalf("exit code = %d, want 0", result.ExitCode)
			}
			waitForState(t, client, torrent, "the torrent with the category rig-archive", func(state rig.TorrentState) bool {
				return state.Category == "rig-archive"
			})
		})
	}
}

func TestFetchAddsTheTorrentWithTheTagsOfTheContainer(t *testing.T) {
	for _, tt := range qbittorrentClients() {
		t.Run(tt.name, func(t *testing.T) {
			client := tt.open(t)
			torrent := declaredTorrent(t, 1<<20)

			result := fetchInto(t, client, torrent, "tags: [ptp, rig-archive]")

			if result.ExitCode != 0 {
				t.Fatalf("exit code = %d, want 0", result.ExitCode)
			}
			waitForState(t, client, torrent, "the torrent with the tags ptp and rig-archive", func(state rig.TorrentState) bool {
				return slices.Equal(state.Tags, []string{"ptp", "rig-archive"})
			})
		})
	}
}

func TestStartPausedDecidesWhetherTheTorrentIsStopped(t *testing.T) {
	for _, tt := range containerClients() {
		t.Run(tt.name+"/startPaused adds it stopped", func(t *testing.T) {
			client := tt.open(t)
			torrent := declaredTorrent(t, 1<<20)

			result := fetchInto(t, client, torrent, "startPaused: true")

			if result.ExitCode != 0 {
				t.Fatalf("exit code = %d, want 0", result.ExitCode)
			}
			waitForState(t, client, torrent, "the stopped torrent", func(state rig.TorrentState) bool {
				return state.Paused
			})
		})
		t.Run(tt.name+"/without it the torrent is started", func(t *testing.T) {
			client := tt.open(t)
			torrent := declaredTorrent(t, 1<<20)

			result := fetchInto(t, client, torrent)

			if result.ExitCode != 0 {
				t.Fatalf("exit code = %d, want 0", result.ExitCode)
			}
			if state := rig.WaitForTorrent(t, client, torrent); state.Paused {
				t.Errorf("the torrent is stopped, want it started")
			}
		})
	}
}
