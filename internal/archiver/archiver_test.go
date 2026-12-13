package archiver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/s0up4200/ptparchiver-go/internal/client"
	"github.com/s0up4200/ptparchiver-go/internal/config"
	"github.com/s0up4200/ptparchiver-go/internal/ptp"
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
	addCtxErrs []error
	closeCalls int
}

func (f *fakeTorrentClient) AddTorrent(ctx context.Context, data []byte, name string, opts client.AddOptions) error {
	f.adds = append(f.adds, addedTorrent{name: name, size: len(data), opts: opts})
	f.addCtxErrs = append(f.addCtxErrs, ctx.Err())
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

type fakePTP struct {
	torrent  ptp.FetchedTorrent
	err      error
	requests []ptp.FetchRequest
	onFetch  func()
}

func newFakePTP(torrentSize int64) *fakePTP {
	return &fakePTP{torrent: ptp.FetchedTorrent{ID: "42", Name: "sample-movie", TotalSize: torrentSize, Data: []byte("sample-movie torrent")}}
}

func (f *fakePTP) Fetch(_ context.Context, request ptp.FetchRequest) (ptp.FetchedTorrent, error) {
	f.requests = append(f.requests, request)
	if f.onFetch != nil {
		f.onFetch()
	}
	if f.err != nil {
		return ptp.FetchedTorrent{}, f.err
	}
	return f.torrent, nil
}

type fakeClock struct {
	now     time.Time
	sleeps  []time.Duration
	onSleep func(sleeps int)
}

func (f *fakeClock) Now() time.Time { return f.now }

func (f *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	f.sleeps = append(f.sleeps, d)
	f.now = f.now.Add(d)
	if f.onSleep != nil {
		f.onSleep(len(f.sleeps))
	}
	return ctx.Err()
}

func containerNames(requests []ptp.FetchRequest) []string {
	names := make([]string, len(requests))
	for i, request := range requests {
		names[i] = request.ContainerName
	}
	return names
}

func testConfig(containers map[string]config.Container) *config.Config {
	return &config.Config{
		ApiUser:    "user",
		ApiKey:     "key",
		BaseURL:    "https://ptp.example.invalid",
		Containers: containers,
		FetchSleep: config.MinFetchSleep,
		Interval:   config.DefaultInterval,
	}
}

func newMoviesArchiver(t *testing.T, source *fakePTP, container config.Container, tc client.TorrentClient) *Client {
	t.Helper()
	container.Client = "remote"
	opener := &fakeOpener{clients: map[string]client.TorrentClient{"remote": tc}}
	cfg := testConfig(map[string]config.Container{"movies": container})
	c, err := NewClient(cfg, "dev", zerolog.Nop(), WithClientOpener(opener), WithPTPSource(source))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

func TestNewClientOpensNoTorrentClient(t *testing.T) {
	opener := &fakeOpener{clients: map[string]client.TorrentClient{"alpha": &fakeTorrentClient{}}}
	cfg := testConfig(map[string]config.Container{"movies": {Size: "1T", Client: "alpha"}})

	if _, err := NewClient(cfg, "dev", zerolog.Nop(), WithClientOpener(opener), WithPTPSource(newFakePTP(1024))); err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if len(opener.opened) != 0 {
		t.Errorf("NewClient opened %v, want nothing before a fetch", opener.opened)
	}
}

func TestFetchForContainerOpensAndClosesOnlyTheClientOfThatContainer(t *testing.T) {
	alpha := &fakeTorrentClient{closeErr: errors.New("socket already gone")}
	opener := &fakeOpener{
		clients: map[string]client.TorrentClient{"alpha": alpha},
		errs:    map[string]error{"bravo": errors.New("connection refused")},
	}
	cfg := testConfig(map[string]config.Container{
		"movies": {Size: "1T", Client: "alpha"},
		"shows":  {Size: "1T", Client: "bravo"},
	})
	c, err := NewClient(cfg, "dev", zerolog.Nop(), WithClientOpener(opener), WithPTPSource(newFakePTP(1024)))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if err := c.FetchForContainer(t.Context(), "movies"); err != nil {
		t.Fatalf("FetchForContainer with another client unreachable: %v", err)
	}

	if want := []string{"alpha"}; !slices.Equal(opener.opened, want) {
		t.Errorf("opened clients = %v, want %v", opener.opened, want)
	}
	if len(alpha.adds) != 1 || alpha.closeCalls != 1 {
		t.Errorf("alpha adds = %d, close calls = %d; want 1 and 1", len(alpha.adds), alpha.closeCalls)
	}
}

func TestFetchAllGoesOnPastAContainerWhoseClientIsUnreachable(t *testing.T) {
	openErr := errors.New("connection refused")
	bravo := &fakeTorrentClient{}
	charlie := &fakeTorrentClient{}
	opener := &fakeOpener{
		clients: map[string]client.TorrentClient{"bravo": bravo, "charlie": charlie},
		errs:    map[string]error{"alpha": openErr},
	}
	cfg := testConfig(map[string]config.Container{
		"c-shows":  {Size: "1T", Client: "charlie"},
		"a-movies": {Size: "1T", Client: "alpha"},
		"b-music":  {Size: "1T", Client: "bravo"},
	})
	source := newFakePTP(1024)
	clock := &fakeClock{}
	c, err := NewClient(cfg, "dev", zerolog.Nop(), WithClientOpener(opener), WithPTPSource(source), WithClock(clock))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	err = c.FetchAll(t.Context())

	if !errors.Is(err, openErr) || !strings.Contains(err.Error(), "a-movies") {
		t.Errorf("FetchAll error = %v, want it to hold %v and name a-movies", err, openErr)
	}
	if err != nil && (strings.Contains(err.Error(), "b-music") || strings.Contains(err.Error(), "c-shows")) {
		t.Errorf("FetchAll error = %v, want it to name only the failed container", err)
	}
	if want := []string{"alpha", "bravo", "charlie"}; !slices.Equal(opener.opened, want) {
		t.Errorf("clients were opened in the order %v, want the order of the container names %v", opener.opened, want)
	}
	if want := []string{"b-music", "c-shows"}; !slices.Equal(containerNames(source.requests), want) {
		t.Errorf("PTP was asked for %v, want %v", containerNames(source.requests), want)
	}
	if len(bravo.adds) != 1 || len(charlie.adds) != 1 {
		t.Errorf("adds bravo = %d, charlie = %d; want 1 each", len(bravo.adds), len(charlie.adds))
	}
	sleep := time.Duration(config.MinFetchSleep) * time.Second
	if want := []time.Duration{sleep, sleep}; !slices.Equal(clock.sleeps, want) {
		t.Errorf("sleeps between containers = %v, want %v", clock.sleeps, want)
	}
}

func TestFetchAllIsNoErrorWhenAContainerIsSkipped(t *testing.T) {
	stalled := &fakeStalledClient{stalled: 3}
	opener := &fakeOpener{clients: map[string]client.TorrentClient{"alpha": stalled}}
	cfg := testConfig(map[string]config.Container{"movies": {Size: "1T", Client: "alpha", MaxStalled: 3}})
	source := newFakePTP(1024)
	c, err := NewClient(cfg, "dev", zerolog.Nop(), WithClientOpener(opener), WithPTPSource(source), WithClock(&fakeClock{}))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if err := c.FetchAll(t.Context()); err != nil {
		t.Errorf("FetchAll error = %v, want nil for a container at maxStalled", err)
	}
	if len(source.requests) != 0 {
		t.Errorf("PTP got %d requests, want none", len(source.requests))
	}
}

func TestFetchAllWithoutContainersIsAnErrorThatItLogs(t *testing.T) {
	var logs bytes.Buffer
	c, err := NewClient(testConfig(nil), "dev", zerolog.New(&logs), WithClientOpener(&fakeOpener{}), WithPTPSource(newFakePTP(1024)), WithClock(&fakeClock{}))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if err := c.FetchAll(t.Context()); err == nil {
		t.Error("FetchAll error = nil, want an error for a config without containers")
	}
	if !strings.Contains(logs.String(), `"level":"error"`) {
		t.Errorf("log = %q, want a line at the error level", logs.String())
	}
}

func TestFetchAllStopsWhenCancelledBetweenContainers(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	alpha := &fakeTorrentClient{}
	opener := &fakeOpener{clients: map[string]client.TorrentClient{"alpha": alpha}}
	cfg := testConfig(map[string]config.Container{
		"a-movies": {Size: "1T", Client: "alpha"},
		"b-shows":  {Size: "1T", Client: "alpha"},
	})
	source := newFakePTP(1024)
	clock := &fakeClock{onSleep: func(int) { cancel() }}
	c, err := NewClient(cfg, "dev", zerolog.Nop(), WithClientOpener(opener), WithPTPSource(source), WithClock(clock))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	err = c.FetchAll(ctx)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("FetchAll error = %v, want context.Canceled", err)
	}
	if want := []string{"a-movies"}; !slices.Equal(containerNames(source.requests), want) {
		t.Errorf("PTP was asked for %v, want %v", containerNames(source.requests), want)
	}
	if len(opener.opened) != 1 {
		t.Errorf("clients were opened %d times, want 1: no client is opened after the cancellation", len(opener.opened))
	}
}

func TestFetchForContainerAddsTheAssignedTorrentWhenCancelledDuringThePTPRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	tc := &fakeTorrentClient{}
	source := newFakePTP(1024)
	source.onFetch = cancel
	c := newMoviesArchiver(t, source, config.Container{Size: "5T"}, tc)

	if err := c.FetchForContainer(ctx, "movies"); err != nil {
		t.Fatalf("FetchForContainer: %v", err)
	}
	if len(tc.adds) != 1 || tc.adds[0].opts.TorrentID != "42" {
		t.Fatalf("adds = %+v, want the assigned torrent 42", tc.adds)
	}
	if tc.addCtxErrs[0] != nil {
		t.Errorf("the add ran on a context with error %v, want one that the cancellation does not reach", tc.addCtxErrs[0])
	}
}

func TestFetchForContainerAsksPTPNothingWhenAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	tc := &fakeTorrentClient{}
	source := newFakePTP(1024)
	c := newMoviesArchiver(t, source, config.Container{Size: "5T"}, tc)

	err := c.FetchForContainer(ctx, "movies")

	if !errors.Is(err, context.Canceled) {
		t.Errorf("FetchForContainer error = %v, want context.Canceled", err)
	}
	if len(source.requests) != 0 || len(tc.adds) != 0 {
		t.Errorf("PTP requests = %d, adds = %d; want none", len(source.requests), len(tc.adds))
	}
}

func TestRunOpensTheClientAgainInTheNextCycleAfterAnOutage(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	alpha := &fakeTorrentClient{}
	opener := &fakeOpener{
		clients: map[string]client.TorrentClient{"alpha": alpha},
		errs:    map[string]error{"alpha": errors.New("connection refused")},
	}
	cfg := testConfig(map[string]config.Container{"movies": {Size: "1T", Client: "alpha"}})
	clock := &fakeClock{onSleep: func(sleeps int) {
		delete(opener.errs, "alpha")
		if sleeps == 2 {
			cancel()
		}
	}}
	c, err := NewClient(cfg, "dev", zerolog.Nop(), WithClientOpener(opener), WithPTPSource(newFakePTP(1024)), WithClock(clock))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if err := c.Run(ctx, 30*time.Minute); err != nil {
		t.Errorf("Run error = %v, want nil after a cancellation", err)
	}

	if want := []string{"alpha", "alpha"}; !slices.Equal(opener.opened, want) {
		t.Errorf("opened clients = %v, want one open for each of the two cycles", opener.opened)
	}
	if len(alpha.adds) != 1 {
		t.Errorf("adds = %d, want 1 from the cycle after the outage", len(alpha.adds))
	}
}

func TestNewClientGivesItsLoggerToThePTPSourceAndTheTorrentClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/archive.php":
			_, _ = w.Write([]byte(`{"Status":"Ok","ContainerID":7,"TorrentID":"12345"}`))
		case "/torrents.php":
			_, _ = w.Write([]byte("d4:infod6:lengthi4096e4:name4:Filmee"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	cfg := testConfig(map[string]config.Container{"movies": {Size: "1T", WatchDir: t.TempDir()}})
	cfg.BaseURL = srv.URL
	var logs bytes.Buffer
	c, err := NewClient(cfg, "dev", zerolog.New(&logs).With().Str("mode", "fetch").Logger())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if err := c.FetchForContainer(t.Context(), "movies"); err != nil {
		t.Fatalf("FetchForContainer: %v", err)
	}

	writers := map[string]string{"status": "the PTP source", "path": "the watch directory client"}
	for line := range strings.Lines(logs.String()) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if entry["mode"] != "fetch" {
			t.Errorf("log line without the mode of the logger: %s", line)
		}
		for field := range writers {
			if _, ok := entry[field]; ok {
				delete(writers, field)
			}
		}
	}
	for field, writer := range writers {
		t.Errorf("no log line with the field %q, so %s did not get the logger", field, writer)
	}
}

func TestRunWaitsUntilTheNextRunThatItLogs(t *testing.T) {
	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(t.Context())
	start := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	cycleLengths := []time.Duration{10 * time.Minute, 40 * time.Minute, time.Minute}
	var wokeAt []time.Time
	clock := &fakeClock{now: start}
	clock.onSleep = func(sleeps int) {
		wokeAt = append(wokeAt, clock.now)
		if sleeps == len(cycleLengths) {
			cancel()
		}
	}
	source := newFakePTP(1024)
	source.onFetch = func() { clock.now = clock.now.Add(cycleLengths[len(source.requests)-1]) }
	opener := &fakeOpener{clients: map[string]client.TorrentClient{"alpha": &fakeTorrentClient{}}}
	cfg := testConfig(map[string]config.Container{"movies": {Size: "1T", Client: "alpha"}})
	c, err := NewClient(cfg, "dev", zerolog.New(&logs), WithClientOpener(opener), WithPTPSource(source), WithClock(clock))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if err := c.Run(ctx, 30*time.Minute); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if want := []time.Duration{20 * time.Minute, 0, 29 * time.Minute}; !slices.Equal(clock.sleeps, want) {
		t.Errorf("waits between cycles = %v, want %v", clock.sleeps, want)
	}
	var logged []time.Time
	for line := range strings.Lines(logs.String()) {
		var entry struct {
			NextRun *time.Time `json:"nextRun"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if entry.NextRun != nil {
			logged = append(logged, entry.NextRun.UTC())
		}
	}
	if !slices.Equal(logged, wokeAt) {
		t.Errorf("logged next runs = %v, want the times the service woke %v", logged, wokeAt)
	}
}

func TestFetchForContainerUsesWatchDirOverClient(t *testing.T) {
	watch := &fakeTorrentClient{}
	opener := &fakeOpener{clients: map[string]client.TorrentClient{"watch:/watch": watch}}
	cfg := testConfig(map[string]config.Container{
		"both": {Size: "5T", Client: "qbit-local", WatchDir: "/watch"},
	})

	c, err := NewClient(cfg, "dev", zerolog.Nop(), WithClientOpener(opener), WithPTPSource(newFakePTP(1024)))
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

func TestNewClientRefusesABadBaseURLBeforeOpeningAClient(t *testing.T) {
	for _, baseURL := range []string{"", "ptp.example.invalid", "ftp://ptp.example.invalid", "https://", "https://ptp.example.invalid:port"} {
		t.Run(baseURL, func(t *testing.T) {
			opener := &fakeOpener{clients: map[string]client.TorrentClient{"remote": &fakeTorrentClient{}}}
			cfg := testConfig(map[string]config.Container{"movies": {Size: "1T", Client: "remote"}})
			cfg.BaseURL = baseURL

			if _, err := NewClient(cfg, "dev", zerolog.Nop(), WithClientOpener(opener)); err == nil {
				t.Fatal("NewClient succeeded, want an error for the base URL")
			}
			if len(opener.opened) != 0 {
				t.Errorf("opened clients = %v, want none before the base URL is accepted", opener.opened)
			}
		})
	}
}

func TestFetchForContainerAsksPTPForTheContainer(t *testing.T) {
	source := newFakePTP(1024)
	c := newMoviesArchiver(t, source, config.Container{Size: "5T", MaxStalled: 3}, &fakeTorrentClient{})

	if err := c.FetchForContainer(t.Context(), "movies"); err != nil {
		t.Fatalf("FetchForContainer: %v", err)
	}
	want := ptp.FetchRequest{ContainerName: "movies", ContainerSize: "5T", MaxStalled: 3}
	if !slices.Equal(source.requests, []ptp.FetchRequest{want}) {
		t.Errorf("PTP requests = %+v, want one of %+v", source.requests, want)
	}
}

func TestFetchForContainerAddsNothingWhenPTPFails(t *testing.T) {
	source := newFakePTP(1024)
	source.err = errors.New("PTP API returned error: container full")
	tc := &fakeTorrentClient{}
	c := newMoviesArchiver(t, source, config.Container{Size: "5T"}, tc)

	err := c.FetchForContainer(t.Context(), "movies")
	if !errors.Is(err, source.err) {
		t.Fatalf("FetchForContainer error = %v, want %v", err, source.err)
	}
	if len(tc.adds) != 0 {
		t.Errorf("client adds = %d, want 0", len(tc.adds))
	}
}

func TestFetchForContainerSendsContainerOptionsToClient(t *testing.T) {
	source := newFakePTP(1024)
	tc := &fakeTorrentClient{}
	c := newMoviesArchiver(t, source, config.Container{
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
	if got.name != "sample-movie" || got.size != len(source.torrent.Data) ||
		got.opts.Category != want.Category || !slices.Equal(got.opts.Tags, want.Tags) ||
		got.opts.Paused != want.Paused || got.opts.TorrentID != want.TorrentID {
		t.Errorf("added %+v, want sample-movie with %d bytes and options %+v", got, len(source.torrent.Data), want)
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
			source := newFakePTP(1024)
			tc := &fakeStalledClient{stalled: tt.stalled, err: tt.counterErr}
			c := newMoviesArchiver(t, source, config.Container{Size: "5T", Category: "ptp-archive", MaxStalled: tt.maxStalled}, tc)

			err := c.FetchForContainer(t.Context(), "movies")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("FetchForContainer error = %v, want %v", err, tt.wantErr)
			}
			wantHits, wantAdds := 0, 0
			if tt.wantFetched {
				wantHits, wantAdds = 1, 1
			}
			if got := len(source.requests); got != wantHits {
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
	source := newFakePTP(1024)
	tc := &fakeTorrentClient{}
	c := newMoviesArchiver(t, source, config.Container{Size: "5T", MaxStalled: 1}, tc)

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
			source := newFakePTP(1024)
			tc := &fakeSpaceClient{readings: []freeSpaceReading{tt.reading}}
			c := newMoviesArchiver(t, source, config.Container{Size: "5T"}, tc)

			err := c.FetchForContainer(t.Context(), "movies")
			if (err != nil) != tt.wantErr {
				t.Fatalf("FetchForContainer error = %v, want error %v", err, tt.wantErr)
			}
			if got := len(source.requests); got != 0 {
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
			source := newFakePTP(1024)
			tc := &fakeSpaceClient{addErr: tt.addErr, readings: tt.readings}
			c := newMoviesArchiver(t, source, config.Container{Size: "5T"}, tc)

			err := c.FetchForContainer(t.Context(), "movies")
			if err == nil {
				t.Fatal("FetchForContainer succeeded, want error")
			}
			if !strings.Contains(err.Error(), "42") || !strings.Contains(err.Error(), tt.wantInErr) {
				t.Errorf("error %q does not name assigned torrent 42 and %q", err, tt.wantInErr)
			}
			if got := len(source.requests); got != 1 {
				t.Errorf("PTP archive requests = %d, want 1", got)
			}
			if got := len(tc.adds); got != tt.wantAdds {
				t.Errorf("client adds = %d, want %d", got, tt.wantAdds)
			}
		})
	}
}
