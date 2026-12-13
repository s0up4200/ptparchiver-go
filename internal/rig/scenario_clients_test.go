package rig_test

import (
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

func TestFetchAddsTheTorrentToTheClient(t *testing.T) {
	for _, tt := range append([]clientCase{watchDirCase}, containerClients()...) {
		t.Run(tt.name, func(t *testing.T) {
			client := tt.open(t)
			torrent := declaredTorrent(t, 1<<20)

			result := fetchInto(t, client, torrent)

			if result.ExitCode != 0 {
				t.Fatalf("exit code = %d, want 0", result.ExitCode)
			}
			rig.WaitForTorrent(t, client, torrent)
		})
	}
}
