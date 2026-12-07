package archiver

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/zeebo/bencode"

	"github.com/s0up4200/ptparchiver-go/internal/config"
)

func TestNewClientSkipsUnusedClientWhenWatchDirIsSet(t *testing.T) {
	var qbitHits atomic.Int32
	qbitSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		qbitHits.Add(1)
		http.Error(w, "unexpected connection to unused client", http.StatusInternalServerError)
	}))
	t.Cleanup(qbitSrv.Close)

	torrentBytes, err := bencode.EncodeBytes(map[string]any{
		"info": map[string]any{
			"name":   "sample-movie",
			"length": int64(1024),
		},
	})
	if err != nil {
		t.Fatalf("bencode.EncodeBytes: %v", err)
	}

	ptpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/archive.php":
			w.Header().Set("Content-Type", "application/json")
			if _, err := w.Write([]byte(`{"Status":"Ok","ContainerID":1,"TorrentID":"42"}`)); err != nil {
				t.Errorf("write archive response: %v", err)
			}
		case "/torrents.php":
			if _, err := w.Write(torrentBytes); err != nil {
				t.Errorf("write torrent response: %v", err)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ptpSrv.Close)

	watchDir := t.TempDir()
	cfg := &config.Config{
		ApiUser: "user",
		ApiKey:  "key",
		BaseURL: ptpSrv.URL,
		QBitClients: map[string]config.QBitConfig{
			"qbit-local": {
				URL:      qbitSrv.URL,
				Username: "admin",
				Password: "secret",
			},
		},
		Containers: map[string]config.Container{
			"both": {
				Size:     "5T",
				Client:   "qbit-local",
				WatchDir: watchDir,
			},
		},
		FetchSleep: config.MinFetchSleep,
		Interval:   config.DefaultInterval,
	}

	c, err := NewClient(cfg, "dev", "none", "unknown")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if got := qbitHits.Load(); got != 0 {
		t.Fatalf("unused qBittorrent client received %d requests during NewClient, want 0", got)
	}

	if err := c.FetchForContainer(t.Context(), "both"); err != nil {
		t.Fatalf("FetchForContainer: %v", err)
	}
	if got := qbitHits.Load(); got != 0 {
		t.Fatalf("unused qBittorrent client received %d requests during fetch, want 0", got)
	}

	savedPath := filepath.Join(watchDir, "sample-movie.torrent")
	gotBytes, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatalf("expected torrent saved to watchDir at %s: %v", savedPath, err)
	}
	if len(gotBytes) != len(torrentBytes) {
		t.Errorf("saved torrent length = %d, want %d", len(gotBytes), len(torrentBytes))
	}
}

func TestFetchForContainerDoesNotDefaultEmptyBaseURL(t *testing.T) {
	cfg := &config.Config{
		ApiUser: "user",
		ApiKey:  "key",
		BaseURL: "",
		Containers: map[string]config.Container{
			"watch": {
				Size:     "1T",
				WatchDir: t.TempDir(),
			},
		},
		FetchSleep: config.MinFetchSleep,
		Interval:   config.DefaultInterval,
	}

	c, err := NewClient(cfg, "dev", "none", "unknown")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if err := c.FetchForContainer(t.Context(), "watch"); err == nil {
		t.Fatal("FetchForContainer succeeded with empty BaseURL, want error")
	}
}
