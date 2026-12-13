package client

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rs/zerolog"

	"github.com/s0up4200/ptparchiver-go/internal/config"
)

type clientRig struct {
	cfg         *config.Config
	httpHits    atomic.Int32
	delugeDials atomic.Int32
}

func newClientRig(t *testing.T) *clientRig {
	t.Helper()
	rig := &clientRig{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rig.httpHits.Add(1)
		switch r.URL.Path {
		case "/qbit/api/v2/auth/login":
			_, _ = w.Write([]byte("Ok."))
		case "/rtorrent":
			w.Header().Set("Content-Type", "text/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0"?><methodResponse><params><param><value><string>rig</string></value></param></params></methodResponse>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			rig.delugeDials.Add(1)
			_ = conn.Close()
		}
	}()

	rig.cfg = &config.Config{
		QBitClients:   map[string]config.QBitConfig{"qb": {URL: srv.URL + "/qbit", Username: "admin", Password: "secret"}},
		RTorrClients:  map[string]config.RTorrConfig{"rt": {URL: srv.URL + "/rtorrent"}},
		DelugeClients: map[string]config.DelugeConfig{"dl": {Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Username: "admin", Password: "secret"}},
	}
	return rig
}

func clientKind(tc TorrentClient) string {
	switch tc.(type) {
	case *QBitClient:
		return "qbittorrent"
	case *RTorrentClient:
		return "rtorrent"
	case *DelugeClient:
		return "deluge"
	case *WatchDirClient:
		return "watch directory"
	default:
		return "unknown"
	}
}

func TestOpenerOpensTheContainerTarget(t *testing.T) {
	rig := newClientRig(t)
	watchDir := filepath.Join(t.TempDir(), "watch")

	tests := []struct {
		name      string
		container config.Container
		wantKind  string
		wantErr   string
	}{
		{name: "qbittorrent", container: config.Container{Client: "qb"}, wantKind: "qbittorrent"},
		{name: "rtorrent", container: config.Container{Client: "rt"}, wantKind: "rtorrent"},
		{name: "deluge", container: config.Container{Client: "dl"}, wantErr: "failed to initialize deluge client dl"},
		{name: "watch directory", container: config.Container{WatchDir: watchDir}, wantKind: "watch directory"},
		{name: "watch directory wins over client", container: config.Container{Client: "qb", WatchDir: watchDir}, wantKind: "watch directory"},
		{name: "unknown client", container: config.Container{Client: "missing"}, wantErr: "client missing not found"},
		{name: "no target", container: config.Container{}, wantErr: "must specify either watchDir or client"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			tc, err := NewOpener(rig.cfg, zerolog.New(&logs)).Open(t.Context(), tt.container)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Open error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			t.Cleanup(func() { _ = tc.Close() })
			if got := clientKind(tc); got != tt.wantKind {
				t.Errorf("Open returned a %s client, want %s", got, tt.wantKind)
			}
			if logs.Len() == 0 {
				t.Error("Open wrote nothing to the logger of the opener")
			}
			logs.Reset()
			_ = tc.AddTorrent(t.Context(), []byte("torrent"), tt.name, AddOptions{TorrentID: "1"})
			if logs.Len() == 0 {
				t.Error("the opened client wrote nothing to the logger of the opener when it added a torrent")
			}
		})
	}

	if _, err := os.Stat(watchDir); err != nil {
		t.Errorf("watch directory was not created: %v", err)
	}
	if rig.delugeDials.Load() == 0 {
		t.Error("the deluge container never dialed the deluge daemon")
	}
}

func TestOpenerStopsWhenContextIsCanceled(t *testing.T) {
	rig := newClientRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	for _, name := range []string{"qb", "rt", "dl"} {
		t.Run(name, func(t *testing.T) {
			_, err := NewOpener(rig.cfg, zerolog.Nop()).Open(ctx, config.Container{Client: name})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Open error = %v, want context.Canceled", err)
			}
		})
	}

	if got := rig.httpHits.Load(); got != 0 {
		t.Errorf("HTTP clients sent %d requests after cancel, want 0", got)
	}
	if got := rig.delugeDials.Load(); got != 0 {
		t.Errorf("deluge dialed %d times after cancel, want 0", got)
	}
}

func TestClientCapabilities(t *testing.T) {
	tests := []struct {
		client        TorrentClient
		wantStalled   bool
		wantFreeSpace bool
	}{
		{client: &QBitClient{}, wantStalled: true, wantFreeSpace: true},
		{client: &RTorrentClient{}, wantStalled: true, wantFreeSpace: false},
		{client: &DelugeClient{}, wantStalled: false, wantFreeSpace: true},
		{client: &WatchDirClient{}, wantStalled: false, wantFreeSpace: false},
	}

	for _, tt := range tests {
		t.Run(clientKind(tt.client), func(t *testing.T) {
			if _, ok := tt.client.(StalledCounter); ok != tt.wantStalled {
				t.Errorf("counts stalled torrents = %v, want %v", ok, tt.wantStalled)
			}
			if _, ok := tt.client.(FreeSpaceReporter); ok != tt.wantFreeSpace {
				t.Errorf("reports free space = %v, want %v", ok, tt.wantFreeSpace)
			}
		})
	}
}
