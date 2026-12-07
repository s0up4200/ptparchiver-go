package archiver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/client"
	"github.com/s0up4200/ptparchiver-go/internal/config"
)

type addedTorrent struct {
	name string
	size int
	opts client.AddOptions
}

type fakeTorrentClient struct {
	addErr     error
	closeErr   error
	adds       []addedTorrent
	closeCalls int
}

func (f *fakeTorrentClient) AddTorrent(_ context.Context, data []byte, name string, opts client.AddOptions) error {
	f.adds = append(f.adds, addedTorrent{name: name, size: len(data), opts: opts})
	return f.addErr
}

func (f *fakeTorrentClient) Close() error {
	f.closeCalls++
	return f.closeErr
}

type freeSpaceReading struct {
	bytes uint64
	err   error
}

type fakeSpaceClient struct {
	fakeTorrentClient
	readings []freeSpaceReading
	calls    int
}

func (f *fakeSpaceClient) GetFreeSpace(context.Context) (uint64, error) {
	reading := f.readings[min(f.calls, len(f.readings)-1)]
	f.calls++
	return reading.bytes, reading.err
}

type fakeStalledClient struct {
	fakeTorrentClient
	stalled    int
	err        error
	categories []string
}

func (f *fakeStalledClient) CountStalledTorrents(_ context.Context, category string) (int, error) {
	f.categories = append(f.categories, category)
	return f.stalled, f.err
}

type fakeOpener struct {
	clients map[string]client.TorrentClient
	errs    map[string]error
	opened  []string
}

func (o *fakeOpener) Open(_ context.Context, container config.Container) (client.TorrentClient, error) {
	target := container.EffectiveClient()
	if container.UsesWatchDir() {
		target = "watch:" + container.WatchDir
	}
	o.opened = append(o.opened, target)
	if err := o.errs[target]; err != nil {
		return nil, err
	}
	tc, ok := o.clients[target]
	if !ok {
		return nil, errors.New("fake opener has no client " + target)
	}
	return tc, nil
}

type fakePTPServer struct {
	url          string
	archiveHits  atomic.Int32
	torrentBytes []byte
}

func startFakePTP(t *testing.T, torrentSize int64) *fakePTPServer {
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
	f.url = srv.URL
	return f
}

func testConfig(baseURL string, containers map[string]config.Container) *config.Config {
	return &config.Config{
		ApiUser:    "user",
		ApiKey:     "key",
		BaseURL:    baseURL,
		Containers: containers,
		FetchSleep: config.MinFetchSleep,
		Interval:   config.DefaultInterval,
	}
}

func newMoviesArchiver(t *testing.T, ptp *fakePTPServer, container config.Container, tc client.TorrentClient) *Client {
	t.Helper()
	container.Client = "remote"
	opener := &fakeOpener{clients: map[string]client.TorrentClient{"remote": tc}}
	cfg := testConfig(ptp.url, map[string]config.Container{"movies": container})
	c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithClientOpener(opener))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

func TestNewClientOpensEachActiveClientOnceInNameOrder(t *testing.T) {
	opener := &fakeOpener{clients: map[string]client.TorrentClient{
		"alpha": &fakeTorrentClient{},
		"bravo": &fakeTorrentClient{},
		"zulu":  &fakeTorrentClient{},
	}}
	cfg := testConfig("https://ptp.example.invalid", map[string]config.Container{
		"a-movies":   {Size: "1T", Client: "zulu"},
		"b-movies":   {Size: "1T", Client: "alpha"},
		"c-movies":   {Size: "1T", Client: "zulu"},
		"d-movies":   {Size: "1T", Client: "bravo"},
		"e-watch":    {Size: "1T", WatchDir: "/watch"},
		"f-shadowed": {Size: "1T", Client: "unused", WatchDir: "/watch"},
	})

	c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithClientOpener(opener))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	if want := []string{"alpha", "bravo", "zulu"}; !slices.Equal(opener.opened, want) {
		t.Errorf("opened clients = %v, want %v", opener.opened, want)
	}
}

func TestNewClientClosesOpenedClientsWhenALaterClientFails(t *testing.T) {
	alpha := &fakeTorrentClient{}
	openErr := errors.New("connection refused")
	opener := &fakeOpener{
		clients: map[string]client.TorrentClient{"alpha": alpha, "charlie": &fakeTorrentClient{}},
		errs:    map[string]error{"bravo": openErr},
	}
	cfg := testConfig("https://ptp.example.invalid", map[string]config.Container{
		"one":   {Size: "1T", Client: "alpha"},
		"two":   {Size: "1T", Client: "bravo"},
		"three": {Size: "1T", Client: "charlie"},
	})

	_, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithClientOpener(opener))
	if !errors.Is(err, openErr) {
		t.Fatalf("NewClient error = %v, want %v", err, openErr)
	}
	if alpha.closeCalls != 1 {
		t.Errorf("alpha closed %d times, want 1", alpha.closeCalls)
	}
	if want := []string{"alpha", "bravo"}; !slices.Equal(opener.opened, want) {
		t.Errorf("opened clients = %v, want %v", opener.opened, want)
	}
}

func TestCloseClosesEveryStartupClient(t *testing.T) {
	alpha := &fakeTorrentClient{closeErr: errors.New("socket already gone")}
	bravo := &fakeTorrentClient{}
	opener := &fakeOpener{clients: map[string]client.TorrentClient{"alpha": alpha, "bravo": bravo}}
	cfg := testConfig("https://ptp.example.invalid", map[string]config.Container{
		"one": {Size: "1T", Client: "alpha"},
		"two": {Size: "1T", Client: "bravo"},
	})

	c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithClientOpener(opener))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	err = c.Close()
	if err == nil || !strings.Contains(err.Error(), "alpha") {
		t.Errorf("Close error = %v, want it to name client alpha", err)
	}
	if alpha.closeCalls != 1 || bravo.closeCalls != 1 {
		t.Errorf("close calls alpha=%d bravo=%d, want 1 each", alpha.closeCalls, bravo.closeCalls)
	}
}

func TestFetchForContainerUsesWatchDirOverClient(t *testing.T) {
	ptp := startFakePTP(t, 1024)
	watch := &fakeTorrentClient{}
	opener := &fakeOpener{clients: map[string]client.TorrentClient{"watch:/watch": watch}}
	cfg := testConfig(ptp.url, map[string]config.Container{
		"both": {Size: "5T", Client: "qbit-local", WatchDir: "/watch"},
	})

	c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithClientOpener(opener))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if len(opener.opened) != 0 {
		t.Fatalf("NewClient opened %v, want nothing before a fetch", opener.opened)
	}

	if err := c.FetchForContainer(t.Context(), "both"); err != nil {
		t.Fatalf("FetchForContainer: %v", err)
	}
	if want := []string{"watch:/watch"}; !slices.Equal(opener.opened, want) {
		t.Errorf("opened clients = %v, want %v", opener.opened, want)
	}
	if len(watch.adds) != 1 || watch.adds[0].opts.TorrentID != "42" {
		t.Errorf("watch directory adds = %+v, want torrent 42", watch.adds)
	}
	if watch.closeCalls != 1 {
		t.Errorf("watch directory client closed %d times, want 1", watch.closeCalls)
	}
}

func TestFetchForContainerDoesNotDefaultEmptyBaseURL(t *testing.T) {
	opener := &fakeOpener{clients: map[string]client.TorrentClient{"watch:/watch": &fakeTorrentClient{}}}
	cfg := testConfig("", map[string]config.Container{"watch": {Size: "1T", WatchDir: "/watch"}})

	c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithClientOpener(opener))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if err := c.FetchForContainer(t.Context(), "watch"); err == nil {
		t.Fatal("FetchForContainer succeeded with empty BaseURL, want error")
	}
}

func TestFetchForContainerSendsContainerOptionsToClient(t *testing.T) {
	ptp := startFakePTP(t, 1024)
	tc := &fakeTorrentClient{}
	c := newMoviesArchiver(t, ptp, config.Container{
		Size:        "5T",
		Category:    "ptp-archive",
		Tags:        []string{"archive", "ptp"},
		StartPaused: true,
	}, tc)

	if err := c.FetchForContainer(t.Context(), "movies"); err != nil {
		t.Fatalf("FetchForContainer: %v", err)
	}
	if len(tc.adds) != 1 {
		t.Fatalf("client adds = %d, want 1", len(tc.adds))
	}
	got := tc.adds[0]
	want := client.AddOptions{Category: "ptp-archive", Tags: []string{"archive", "ptp"}, Paused: true, TorrentID: "42"}
	if got.name != "sample-movie" || got.size != len(ptp.torrentBytes) ||
		got.opts.Category != want.Category || !slices.Equal(got.opts.Tags, want.Tags) ||
		got.opts.Paused != want.Paused || got.opts.TorrentID != want.TorrentID {
		t.Errorf("added %+v, want sample-movie with %d bytes and options %+v", got, len(ptp.torrentBytes), want)
	}
}

func TestFetchForContainerEnforcesMaxStalled(t *testing.T) {
	counterErr := errors.New("torrent list unavailable")
	tests := []struct {
		name        string
		maxStalled  int
		stalled     int
		counterErr  error
		wantErr     error
		wantFetched bool
	}{
		{name: "below the limit fetches", maxStalled: 3, stalled: 2, wantFetched: true},
		{name: "at the limit skips", maxStalled: 3, stalled: 3},
		{name: "above the limit skips", maxStalled: 3, stalled: 4},
		{name: "no limit ignores stalled torrents", maxStalled: 0, stalled: 10, wantFetched: true},
		{name: "counter failure is an error", maxStalled: 3, counterErr: counterErr, wantErr: counterErr},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ptp := startFakePTP(t, 1024)
			tc := &fakeStalledClient{stalled: tt.stalled, err: tt.counterErr}
			c := newMoviesArchiver(t, ptp, config.Container{Size: "5T", Category: "ptp-archive", MaxStalled: tt.maxStalled}, tc)

			err := c.FetchForContainer(t.Context(), "movies")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("FetchForContainer error = %v, want %v", err, tt.wantErr)
			}
			wantHits, wantAdds := 0, 0
			if tt.wantFetched {
				wantHits, wantAdds = 1, 1
			}
			if got := int(ptp.archiveHits.Load()); got != wantHits {
				t.Errorf("PTP archive requests = %d, want %d", got, wantHits)
			}
			if got := len(tc.adds); got != wantAdds {
				t.Errorf("client adds = %d, want %d", got, wantAdds)
			}
			if tt.maxStalled > 0 && !slices.Equal(tc.categories, []string{"ptp-archive"}) {
				t.Errorf("stalled count categories = %v, want [ptp-archive]", tc.categories)
			}
		})
	}
}

func TestFetchForContainerIgnoresMaxStalledForClientsThatCannotCount(t *testing.T) {
	ptp := startFakePTP(t, 1024)
	tc := &fakeTorrentClient{}
	c := newMoviesArchiver(t, ptp, config.Container{Size: "5T", MaxStalled: 1}, tc)

	if err := c.FetchForContainer(t.Context(), "movies"); err != nil {
		t.Fatalf("FetchForContainer: %v", err)
	}
	if len(tc.adds) != 1 {
		t.Errorf("client adds = %d, want 1", len(tc.adds))
	}
}

func TestFetchForContainerChecksFreeSpaceBeforeAskingPTP(t *testing.T) {
	tests := []struct {
		name    string
		reading freeSpaceReading
		wantErr bool
	}{
		{name: "lookup failure is an error", reading: freeSpaceReading{err: errors.New("maindata unavailable")}, wantErr: true},
		{name: "zero free space skips the fetch", reading: freeSpaceReading{bytes: 0}, wantErr: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ptp := startFakePTP(t, 1024)
			tc := &fakeSpaceClient{readings: []freeSpaceReading{tt.reading}}
			c := newMoviesArchiver(t, ptp, config.Container{Size: "5T"}, tc)

			err := c.FetchForContainer(t.Context(), "movies")
			if (err != nil) != tt.wantErr {
				t.Fatalf("FetchForContainer error = %v, want error %v", err, tt.wantErr)
			}
			if got := ptp.archiveHits.Load(); got != 0 {
				t.Errorf("PTP archive requests = %d, want 0", got)
			}
			if got := len(tc.adds); got != 0 {
				t.Errorf("client adds = %d, want 0", got)
			}
		})
	}
}

func TestFetchForContainerReportsAssignedTorrentOnFailure(t *testing.T) {
	plenty := freeSpaceReading{bytes: 1 << 30}
	tests := []struct {
		name      string
		readings  []freeSpaceReading
		addErr    error
		wantAdds  int
		wantInErr string
	}{
		{name: "too little space for the assigned torrent", readings: []freeSpaceReading{{bytes: 1100}}, wantInErr: "free space"},
		{name: "space used up while PTP was asked", readings: []freeSpaceReading{plenty, {bytes: 1100}}, wantInErr: "free space"},
		{name: "free space lookup fails after PTP assigned", readings: []freeSpaceReading{plenty, {err: errors.New("maindata unavailable")}}, wantInErr: "free space"},
		{name: "client rejects the assigned torrent", readings: []freeSpaceReading{plenty}, addErr: errors.New("torrent file not valid"), wantAdds: 1, wantInErr: "torrent file not valid"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ptp := startFakePTP(t, 1024)
			tc := &fakeSpaceClient{addErr: tt.addErr, readings: tt.readings}
			c := newMoviesArchiver(t, ptp, config.Container{Size: "5T"}, tc)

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
			if got := len(tc.adds); got != tt.wantAdds {
				t.Errorf("client adds = %d, want %d", got, tt.wantAdds)
			}
		})
	}
}
