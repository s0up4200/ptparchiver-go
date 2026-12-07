package archiver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

	savedPath := filepath.Join(watchDir, "sample-movie.42.torrent")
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

type fakeQBitServer struct {
	freeSpace      int64
	maindataCode   int
	laterFreeSpace *int64
	laterCode      int
	addCode        int

	mu            sync.Mutex
	maindataCalls int
	addForms      []map[string]string
}

func (f *fakeQBitServer) freeSpaceReply() (int64, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.maindataCalls++
	if f.maindataCalls > 1 {
		if f.laterCode != 0 {
			return 0, f.laterCode
		}
		if f.laterFreeSpace != nil {
			return *f.laterFreeSpace, 0
		}
	}
	return f.freeSpace, f.maindataCode
}

func (f *fakeQBitServer) adds() []map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.addForms)
}

type fakePTPServer struct {
	archiveHits  atomic.Int32
	torrentBytes []byte
}

func startFakePTP(t *testing.T, torrentSize int64) (*fakePTPServer, string) {
	t.Helper()
	f := &fakePTPServer{torrentBytes: mustEncodeBencode(t, map[string]any{
		"info": map[string]any{"name": "sample-movie", "length": torrentSize},
	})}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/archive.php":
			f.archiveHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Status":"Ok","ContainerID":1,"TorrentID":"42"}`))
		case "/torrents.php":
			_, _ = w.Write(f.torrentBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func startFakeQBit(t *testing.T, f *fakeQBitServer) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/sync/maindata":
			freeSpace, code := f.freeSpaceReply()
			if code != 0 {
				w.WriteHeader(code)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"rid":1,"server_state":{"free_space_on_disk":%d}}`, freeSpace)
		case "/api/v2/torrents/add":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			form := map[string]string{}
			for k, v := range r.MultipartForm.Value {
				form[k] = strings.Join(v, "|")
			}
			f.mu.Lock()
			f.addForms = append(f.addForms, form)
			f.mu.Unlock()
			if f.addCode != 0 {
				w.WriteHeader(f.addCode)
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("Ok."))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func newQBitArchiver(t *testing.T, ptpURL, qbitURL string, container config.Container) *Client {
	t.Helper()
	container.Client = "qbit"
	cfg := &config.Config{
		ApiUser:     "user",
		ApiKey:      "key",
		BaseURL:     ptpURL,
		QBitClients: map[string]config.QBitConfig{"qbit": {URL: qbitURL, Username: "admin", Password: "secret"}},
		Containers:  map[string]config.Container{"movies": container},
		FetchSleep:  config.MinFetchSleep,
		Interval:    config.DefaultInterval,
	}
	c, err := NewClient(cfg, "dev", "none", "unknown")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

func TestFetchForContainerSendsContainerOptionsToQBit(t *testing.T) {
	ptp, ptpURL := startFakePTP(t, 1024)
	qbit := &fakeQBitServer{freeSpace: 1 << 30}
	c := newQBitArchiver(t, ptpURL, startFakeQBit(t, qbit), config.Container{
		Size:        "5T",
		Category:    "ptp-archive",
		Tags:        []string{" archive ", "", "ptp"},
		StartPaused: true,
	})

	if err := c.FetchForContainer(t.Context(), "movies"); err != nil {
		t.Fatalf("FetchForContainer: %v", err)
	}
	if got := ptp.archiveHits.Load(); got != 1 {
		t.Fatalf("PTP archive requests = %d, want 1", got)
	}
	adds := qbit.adds()
	if len(adds) != 1 {
		t.Fatalf("qBittorrent add requests = %d, want 1", len(adds))
	}
	form := adds[0]
	want := map[string]string{"tags": "archive,ptp", "category": "ptp-archive", "paused": "true", "stopped": "true"}
	for k, v := range want {
		if form[k] != v {
			t.Errorf("add form %s = %q, want %q", k, form[k], v)
		}
	}
}

func TestFetchForContainerChecksFreeSpaceBeforeAskingPTP(t *testing.T) {
	tests := []struct {
		name    string
		qbit    *fakeQBitServer
		wantErr bool
	}{
		{name: "lookup failure is an error", qbit: &fakeQBitServer{maindataCode: http.StatusInternalServerError}, wantErr: true},
		{name: "negative reading is an error", qbit: &fakeQBitServer{freeSpace: -1}, wantErr: true},
		{name: "zero free space skips the fetch", qbit: &fakeQBitServer{freeSpace: 0}, wantErr: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ptp, ptpURL := startFakePTP(t, 1024)
			c := newQBitArchiver(t, ptpURL, startFakeQBit(t, tt.qbit), config.Container{Size: "5T"})

			err := c.FetchForContainer(t.Context(), "movies")
			if (err != nil) != tt.wantErr {
				t.Fatalf("FetchForContainer error = %v, want error %v", err, tt.wantErr)
			}
			if got := ptp.archiveHits.Load(); got != 0 {
				t.Errorf("PTP archive requests = %d, want 0", got)
			}
			if got := len(tt.qbit.adds()); got != 0 {
				t.Errorf("qBittorrent add requests = %d, want 0", got)
			}
		})
	}
}

func TestFetchForContainerReportsAssignedTorrentOnFailure(t *testing.T) {
	tests := []struct {
		name      string
		qbit      *fakeQBitServer
		wantAdds  int
		wantInErr string
	}{
		{name: "too little space for the assigned torrent", qbit: &fakeQBitServer{freeSpace: 1100}, wantAdds: 0, wantInErr: "free space"},
		{name: "space used up while PTP was asked", qbit: &fakeQBitServer{freeSpace: 1 << 30, laterFreeSpace: new(int64(1100))}, wantAdds: 0, wantInErr: "free space"},
		{name: "free space lookup fails after PTP assigned", qbit: &fakeQBitServer{freeSpace: 1 << 30, laterCode: http.StatusInternalServerError}, wantAdds: 0, wantInErr: "free space"},
		{name: "client rejects the assigned torrent", qbit: &fakeQBitServer{freeSpace: 1 << 30, addCode: http.StatusUnsupportedMediaType}, wantAdds: 1, wantInErr: "torrent file not valid"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ptp, ptpURL := startFakePTP(t, 1024)
			c := newQBitArchiver(t, ptpURL, startFakeQBit(t, tt.qbit), config.Container{Size: "5T"})

			err := c.FetchForContainer(t.Context(), "movies")
			if err == nil {
				t.Fatal("FetchForContainer succeeded, want error")
			}
			if !strings.Contains(err.Error(), "42") || !strings.Contains(err.Error(), tt.wantInErr) {
				t.Errorf("error %q does not name assigned torrent 42 and %q", err, tt.wantInErr)
			}
			if got := ptp.archiveHits.Load(); got != 1 {
				t.Errorf("PTP archive requests = %d, want 1", got)
			}
			if got := len(tt.qbit.adds()); got != tt.wantAdds {
				t.Errorf("qBittorrent add requests = %d, want %d", got, tt.wantAdds)
			}
		})
	}
}
