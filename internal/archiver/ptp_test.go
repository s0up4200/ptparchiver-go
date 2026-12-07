package archiver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zeebo/bencode"

	"github.com/s0up4200/ptparchiver-go/internal/config"
)

func mustEncodeBencode(t *testing.T, v any) []byte {
	t.Helper()
	b, err := bencode.EncodeBytes(v)
	if err != nil {
		t.Fatalf("bencode.EncodeBytes: %v", err)
	}
	return b
}

func newTestArchiverConfig(baseURL string) *config.Config {
	return &config.Config{
		ApiUser: "test-user",
		ApiKey:  "test-key",
		BaseURL: baseURL,
		Containers: map[string]config.Container{
			"movies": {
				Size:       "5T",
				MaxStalled: 3,
			},
		},
		FetchSleep: config.MinFetchSleep,
		Interval:   config.DefaultInterval,
	}
}

func TestFetchTorrentValidSingleAndMultiFile(t *testing.T) {
	t.Run("single-file torrent", func(t *testing.T) {
		wantBytes := mustEncodeBencode(t, map[string]any{
			"info": map[string]any{
				"name":   "Single.Movie.2024.mkv",
				"length": int64(4096),
			},
		})

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("ApiUser"); got != "test-user" {
				t.Errorf("ApiUser = %q, want test-user", got)
			}
			if got := r.Header.Get("ApiKey"); got != "test-key" {
				t.Errorf("ApiKey = %q, want test-key", got)
			}
			switch r.URL.Path {
			case "/archive.php":
				if got := r.URL.Query().Get("action"); got != "fetch" {
					t.Errorf("archive action = %q, want fetch", got)
				}
				if got := r.URL.Query().Get("ContainerName"); got != "movies" {
					t.Errorf("ContainerName = %q, want movies", got)
				}
				if got := r.URL.Query().Get("ContainerSize"); got != "5T" {
					t.Errorf("ContainerSize = %q, want 5T", got)
				}
				if got := r.URL.Query().Get("MaxStalled"); got != "3" {
					t.Errorf("MaxStalled = %q, want 3", got)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Status":"Ok","ContainerID":7,"TorrentID":"12345"}`))
			case "/torrents.php":
				if got := r.URL.Query().Get("action"); got != "download" {
					t.Errorf("download action = %q, want download", got)
				}
				if got := r.URL.Query().Get("id"); got != "12345" {
					t.Errorf("download id = %q, want 12345", got)
				}
				_, _ = w.Write(wantBytes)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		cfg := newTestArchiverConfig(srv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		got, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
		if err != nil {
			t.Fatalf("FetchTorrent: %v", err)
		}
		if got.ID != "12345" {
			t.Errorf("ID = %q, want 12345", got.ID)
		}
		if got.Name != "Single.Movie.2024.mkv" {
			t.Errorf("Name = %q, want Single.Movie.2024.mkv", got.Name)
		}
		if got.TotalSize != 4096 {
			t.Errorf("TotalSize = %d, want 4096", got.TotalSize)
		}
		if !bytes.Equal(got.Data, wantBytes) {
			t.Errorf("Data mismatch: got %d bytes, want %d bytes", len(got.Data), len(wantBytes))
		}
	})

	t.Run("multi-file torrent", func(t *testing.T) {
		wantBytes := mustEncodeBencode(t, map[string]any{
			"info": map[string]any{
				"name": "Multi.Movie.2024",
				"files": []map[string]any{
					{"length": int64(1500), "path": []string{"movie.mkv"}},
					{"length": int64(500), "path": []string{"subs", "en.srt"}},
					{"length": int64(0), "path": []string{"empty.nfo"}},
				},
			},
		})

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive.php":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Status":"Ok","ContainerID":9,"TorrentID":"67890"}`))
			case "/torrents.php":
				_, _ = w.Write(wantBytes)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		cfg := newTestArchiverConfig(srv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithHTTPClient(srv.Client()))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		got, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
		if err != nil {
			t.Fatalf("FetchTorrent: %v", err)
		}
		if got.ID != "67890" {
			t.Errorf("ID = %q, want 67890", got.ID)
		}
		if got.Name != "Multi.Movie.2024" {
			t.Errorf("Name = %q, want Multi.Movie.2024", got.Name)
		}
		if got.TotalSize != 2000 {
			t.Errorf("TotalSize = %d, want 2000", got.TotalSize)
		}
		if !bytes.Equal(got.Data, wantBytes) {
			t.Errorf("Data mismatch: got %d bytes, want %d bytes", len(got.Data), len(wantBytes))
		}
	})
}

func TestFetchTorrentTimeoutsAndContextCancellation(t *testing.T) {
	t.Run("default timeout cancels hanging request at 60s", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			hc := &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					<-req.Context().Done()
					return nil, req.Context().Err()
				}),
			}

			cfg := newTestArchiverConfig("https://ptp.test")
			c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithHTTPClient(hc))
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}

			start := time.Now()
			_, err = c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
			elapsed := time.Since(start)
			if err == nil {
				t.Fatal("FetchTorrent succeeded on hanging request, want 60s timeout error")
			}
			if elapsed != 60*time.Second {
				t.Fatalf("default timeout elapsed = %v, want 60s", elapsed)
			}
		})
	})

	t.Run("archive endpoint timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		t.Cleanup(srv.Close)

		injected := &http.Client{Timeout: 40 * time.Millisecond}
		cfg := newTestArchiverConfig(srv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithHTTPClient(injected))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		_, err = c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
		if err == nil {
			t.Fatal("FetchTorrent succeeded on hanging archive.php, want timeout error")
		}
		if injected.CheckRedirect != nil {
			t.Error("NewClient mutated caller's http.Client CheckRedirect")
		}
	})

	t.Run("torrent download timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive.php":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Status":"Ok","TorrentID":"55"}`))
			case "/torrents.php":
				<-r.Context().Done()
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		cfg := newTestArchiverConfig(srv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithHTTPClient(&http.Client{Timeout: 40 * time.Millisecond}))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		_, err = c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
		if err == nil {
			t.Fatal("FetchTorrent succeeded on hanging torrents.php, want timeout error")
		}
	})

	t.Run("context canceled in flight", func(t *testing.T) {
		started := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-r.Context().Done()
		}))
		t.Cleanup(srv.Close)

		cfg := newTestArchiverConfig(srv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		errCh := make(chan error, 1)
		go func() {
			_, err := c.FetchTorrent(ctx, "movies", cfg.Containers["movies"])
			errCh <- err
		}()

		<-started
		cancel()

		err = <-errCh
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("FetchTorrent error = %v, want context.Canceled", err)
		}
	})

	t.Run("pre-canceled context sends no requests", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		t.Cleanup(srv.Close)

		cfg := newTestArchiverConfig(srv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err = c.FetchTorrent(ctx, "movies", cfg.Containers["movies"])
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("FetchTorrent error = %v, want context.Canceled", err)
		}
		if got := hits.Load(); got != 0 {
			t.Errorf("server received %d requests for canceled context, want 0", got)
		}
	})
}

func TestFetchTorrentRedirectPolicy(t *testing.T) {
	validTorrent := mustEncodeBencode(t, map[string]any{
		"info": map[string]any{
			"name":   "Redirect.Movie.mkv",
			"length": int64(2048),
		},
	})

	t.Run("same-origin redirect succeeds and keeps credentials", func(t *testing.T) {
		var redirectedHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive.php":
				http.Redirect(w, r, "/v2/archive.php", http.StatusFound)
			case "/v2/archive.php":
				redirectedHits.Add(1)
				if r.Header.Get("ApiUser") != "test-user" || r.Header.Get("ApiKey") != "test-key" {
					t.Errorf("missing credentials after same-origin redirect: user=%q key=%q", r.Header.Get("ApiUser"), r.Header.Get("ApiKey"))
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Status":"Ok","TorrentID":"77"}`))
			case "/torrents.php":
				http.Redirect(w, r, "/v2/torrents.php", http.StatusTemporaryRedirect)
			case "/v2/torrents.php":
				redirectedHits.Add(1)
				if r.Header.Get("ApiUser") != "test-user" || r.Header.Get("ApiKey") != "test-key" {
					t.Errorf("missing credentials after same-origin download redirect")
				}
				_, _ = w.Write(validTorrent)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		cfg := newTestArchiverConfig(srv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		got, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
		if err != nil {
			t.Fatalf("FetchTorrent: %v", err)
		}
		if got.ID != "77" || got.TotalSize != 2048 {
			t.Errorf("got = %+v, want ID=77 TotalSize=2048", got)
		}
		if redirectedHits.Load() != 2 {
			t.Errorf("redirectedHits = %d, want 2", redirectedHits.Load())
		}
	})

	t.Run("cross-port redirect on archive.php is rejected without leaking credentials", func(t *testing.T) {
		var thirdPartyHits atomic.Int32
		thirdParty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			thirdPartyHits.Add(1)
			t.Errorf("third-party server received leaked headers: ApiUser=%q ApiKey=%q", r.Header.Get("ApiUser"), r.Header.Get("ApiKey"))
		}))
		t.Cleanup(thirdParty.Close)

		ptpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, thirdParty.URL+"/steal", http.StatusFound)
		}))
		t.Cleanup(ptpSrv.Close)

		cfg := newTestArchiverConfig(ptpSrv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		if _, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"]); err == nil {
			t.Fatal("FetchTorrent followed cross-port redirect, want error")
		}
		if got := thirdPartyHits.Load(); got != 0 {
			t.Fatalf("third-party server received %d requests, want 0", got)
		}
	})

	t.Run("cross-host redirect on archive.php is rejected", func(t *testing.T) {
		ptpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://evil.invalid/steal", http.StatusFound)
		}))
		t.Cleanup(ptpSrv.Close)

		cfg := newTestArchiverConfig(ptpSrv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		_, err = c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
		if err == nil {
			t.Fatal("FetchTorrent followed cross-host redirect, want error")
		}
		if !strings.Contains(err.Error(), "redirect") {
			t.Errorf("error = %q, want mention of redirect", err)
		}
	})

	t.Run("cross-host redirect on torrents.php is rejected without leaking credentials", func(t *testing.T) {
		var thirdPartyHits atomic.Int32
		thirdParty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			thirdPartyHits.Add(1)
			t.Errorf("third-party server received leaked download headers: ApiUser=%q ApiKey=%q", r.Header.Get("ApiUser"), r.Header.Get("ApiKey"))
		}))
		t.Cleanup(thirdParty.Close)

		ptpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive.php":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Status":"Ok","TorrentID":"88"}`))
			case "/torrents.php":
				http.Redirect(w, r, thirdParty.URL+"/steal.torrent", http.StatusFound)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(ptpSrv.Close)

		cfg := newTestArchiverConfig(ptpSrv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		if _, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"]); err == nil {
			t.Fatal("FetchTorrent followed cross-host redirect on torrents.php, want error")
		}
		if got := thirdPartyHits.Load(); got != 0 {
			t.Fatalf("third-party server received %d requests, want 0", got)
		}
	})

	t.Run("HTTPS to HTTP downgrade is rejected without leaking credentials", func(t *testing.T) {
		var plainHits atomic.Int32
		plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			plainHits.Add(1)
			t.Errorf("plain HTTP server received leaked headers: ApiUser=%q ApiKey=%q", r.Header.Get("ApiUser"), r.Header.Get("ApiKey"))
		}))
		t.Cleanup(plainSrv.Close)

		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, plainSrv.URL+"/downgraded", http.StatusFound)
		}))
		t.Cleanup(tlsSrv.Close)

		cfg := newTestArchiverConfig(tlsSrv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithHTTPClient(tlsSrv.Client()))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		_, err = c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
		if err == nil {
			t.Fatal("FetchTorrent followed HTTPS-to-HTTP downgrade, want error")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "downgrade") {
			t.Errorf("error = %q, want mention of downgrade", err)
		}
		if got := plainHits.Load(); got != 0 {
			t.Fatalf("plain HTTP server received %d requests, want 0", got)
		}
	})

	t.Run("HTTPS to HTTP same-host same-port downgrade is rejected", func(t *testing.T) {
		var tlsSrv *httptest.Server
		tlsSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			downgraded := strings.Replace(tlsSrv.URL, "https://", "http://", 1) + "/downgraded"
			http.Redirect(w, r, downgraded, http.StatusFound)
		}))
		t.Cleanup(tlsSrv.Close)

		cfg := newTestArchiverConfig(tlsSrv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithHTTPClient(tlsSrv.Client()))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		_, err = c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
		if err == nil {
			t.Fatal("FetchTorrent followed same-host HTTPS downgrade, want error")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "downgrade") {
			t.Errorf("error = %q, want mention of downgrade", err)
		}
	})

	t.Run("same-origin hop followed by cross-host hop is rejected", func(t *testing.T) {
		var thirdPartyHits atomic.Int32
		thirdParty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			thirdPartyHits.Add(1)
		}))
		t.Cleanup(thirdParty.Close)

		ptpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive.php":
				http.Redirect(w, r, "/hop1", http.StatusFound)
			case "/hop1":
				http.Redirect(w, r, thirdParty.URL+"/steal", http.StatusFound)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(ptpSrv.Close)

		cfg := newTestArchiverConfig(ptpSrv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		if _, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"]); err == nil {
			t.Fatal("FetchTorrent followed second-hop cross-host redirect, want error")
		}
		if got := thirdPartyHits.Load(); got != 0 {
			t.Fatalf("third-party server received %d requests, want 0", got)
		}
	})

	t.Run("redirect loop is bounded", func(t *testing.T) {
		ptpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/archive.php", http.StatusFound)
		}))
		t.Cleanup(ptpSrv.Close)

		cfg := newTestArchiverConfig(ptpSrv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		if _, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"]); err == nil {
			t.Fatal("FetchTorrent succeeded on redirect loop, want error")
		}
	})

	t.Run("redirect loop stays bounded with permissive injected CheckRedirect", func(t *testing.T) {
		var hops atomic.Int32
		ptpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hops.Add(1) > 15 {
				http.Error(w, "exceeded safety cap", http.StatusLoopDetected)
				return
			}
			http.Redirect(w, r, "/archive.php", http.StatusFound)
		}))
		t.Cleanup(ptpSrv.Close)

		injected := &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return nil
			},
		}
		cfg := newTestArchiverConfig(ptpSrv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithHTTPClient(injected))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		_, err = c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
		if err == nil {
			t.Fatal("FetchTorrent succeeded on redirect loop with permissive CheckRedirect, want error")
		}
		if !strings.Contains(err.Error(), "stopped after 10 redirects") {
			t.Errorf("error = %q, want stopped after 10 redirects", err)
		}
		if got := hops.Load(); got != 10 {
			t.Errorf("hops = %d, want 10", got)
		}
	})

	t.Run("HTTPS upgrade pins subsequent hops to upgraded port", func(t *testing.T) {
		var port80HTTPSHits atomic.Int32
		hc := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.String() {
				case "http://ptp.test/archive.php?ContainerName=movies&ContainerSize=5T&MaxStalled=3&action=fetch":
					return &http.Response{
						StatusCode: http.StatusFound,
						Status:     "302 Found",
						Header:     http.Header{"Location": {"https://ptp.test/v2/archive.php"}},
						Body:       io.NopCloser(strings.NewReader("")),
						Request:    req,
					}, nil
				case "https://ptp.test/v2/archive.php":
					return &http.Response{
						StatusCode: http.StatusFound,
						Status:     "302 Found",
						Header:     http.Header{"Location": {"https://ptp.test:80/evil"}},
						Body:       io.NopCloser(strings.NewReader("")),
						Request:    req,
					}, nil
				case "https://ptp.test:80/evil":
					port80HTTPSHits.Add(1)
					return &http.Response{
						StatusCode: http.StatusOK,
						Status:     "200 OK",
						Body:       io.NopCloser(strings.NewReader(`{"Status":"Ok","TorrentID":"42"}`)),
						Request:    req,
					}, nil
				default:
					return &http.Response{
						StatusCode: http.StatusNotFound,
						Status:     "404 Not Found",
						Body:       io.NopCloser(strings.NewReader("")),
						Request:    req,
					}, nil
				}
			}),
		}

		cfg := newTestArchiverConfig("http://ptp.test")
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithHTTPClient(hc))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		if _, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"]); err == nil {
			t.Fatal("FetchTorrent followed redirect to https://ptp.test:80 after upgrading to 443, want error")
		}
		if got := port80HTTPSHits.Load(); got != 0 {
			t.Errorf("https://ptp.test:80 received %d hits, want 0", got)
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type trackingReadCloser struct {
	io.ReadCloser
	closed atomic.Bool
}

func (t *trackingReadCloser) Close() error {
	t.closed.Store(true)
	return t.ReadCloser.Close()
}

func TestFetchTorrentStatusChecksBodyCloseAndBoundedReads(t *testing.T) {
	validTorrent := mustEncodeBencode(t, map[string]any{
		"info": map[string]any{
			"name":   "Valid.Movie.mkv",
			"length": int64(1024),
		},
	})

	t.Run("non-200 on archive.php fails even with valid JSON body", func(t *testing.T) {
		var downloadHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive.php":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"Status":"Ok","TorrentID":"42"}`))
			case "/torrents.php":
				downloadHits.Add(1)
				_, _ = w.Write(validTorrent)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		watchDir := t.TempDir()
		cfg := newTestArchiverConfig(srv.URL)
		cfg.Containers["movies"] = config.Container{Size: "5T", WatchDir: watchDir}

		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		err = c.FetchForContainer(t.Context(), "movies")
		if err == nil {
			t.Fatal("FetchForContainer succeeded on archive.php HTTP 503, want error")
		}
		if !strings.Contains(err.Error(), "503") {
			t.Errorf("error = %q, want HTTP 503 status", err)
		}
		if got := downloadHits.Load(); got != 0 {
			t.Errorf("torrents.php received %d hits after archive.php 503, want 0", got)
		}
		entries, err := os.ReadDir(watchDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		if len(entries) != 0 {
			t.Errorf("watchDir has %d files after archive.php 503, want 0", len(entries))
		}
	})

	t.Run("non-200 on torrents.php fails even with valid bencode body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive.php":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Status":"Ok","TorrentID":"42"}`))
			case "/torrents.php":
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write(validTorrent)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		watchDir := t.TempDir()
		cfg := newTestArchiverConfig(srv.URL)
		cfg.Containers["movies"] = config.Container{Size: "5T", WatchDir: watchDir}

		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		err = c.FetchForContainer(t.Context(), "movies")
		if err == nil {
			t.Fatal("FetchForContainer succeeded on torrents.php HTTP 502, want error")
		}
		if !strings.Contains(err.Error(), "502") {
			t.Errorf("error = %q, want HTTP 502 status", err)
		}
		entries, err := os.ReadDir(watchDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		if len(entries) != 0 {
			t.Errorf("watchDir has %d files after torrents.php 502, want 0", len(entries))
		}
	})

	t.Run("archive response body is closed before torrents.php request", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive.php":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Status":"Ok","TorrentID":"42"}`))
			case "/torrents.php":
				_, _ = w.Write(validTorrent)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		var archiveBody *trackingReadCloser
		var closedBeforeDownload atomic.Bool
		baseTransport := srv.Client().Transport
		hc := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/torrents.php" && archiveBody != nil {
					closedBeforeDownload.Store(archiveBody.closed.Load())
				}
				resp, err := baseTransport.RoundTrip(req)
				if err != nil {
					return nil, err
				}
				if req.URL.Path == "/archive.php" {
					archiveBody = &trackingReadCloser{ReadCloser: resp.Body}
					resp.Body = archiveBody
				}
				return resp, nil
			}),
		}

		cfg := newTestArchiverConfig(srv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithHTTPClient(hc))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		if _, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"]); err != nil {
			t.Fatalf("FetchTorrent: %v", err)
		}
		if !closedBeforeDownload.Load() {
			t.Fatal("archive.php response body was still open when torrents.php request started")
		}
	})

	t.Run("oversized archive response is rejected without unbounded read", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			flusher, _ := w.(http.Flusher)
			_, _ = w.Write([]byte(`{"Status":"Ok","TorrentID":"42"}`))
			chunk := bytes.Repeat([]byte(" "), 64*1024)
			for written := int64(0); written <= maxArchiveResponseBytes+int64(len(chunk)); written += int64(len(chunk)) {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
		}))
		t.Cleanup(srv.Close)

		cfg := newTestArchiverConfig(srv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		_, err = c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
		if err == nil {
			t.Fatal("FetchTorrent succeeded on oversized archive.php response, want error")
		}
		if !strings.Contains(err.Error(), "exceeds maximum") {
			t.Errorf("error = %q, want size limit error", err)
		}
	})

	t.Run("oversized torrent download is rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive.php":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Status":"Ok","TorrentID":"42"}`))
			case "/torrents.php":
				flusher, _ := w.(http.Flusher)
				chunk := bytes.Repeat([]byte("a"), 64*1024)
				for written := int64(0); written <= maxTorrentBytes+int64(len(chunk)); written += int64(len(chunk)) {
					if _, err := w.Write(chunk); err != nil {
						return
					}
					if flusher != nil {
						flusher.Flush()
					}
				}
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		cfg := newTestArchiverConfig(srv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		_, err = c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
		if err == nil {
			t.Fatal("FetchTorrent succeeded on oversized torrents.php response, want error")
		}
		if !strings.Contains(err.Error(), "exceeds maximum") {
			t.Errorf("error = %q, want size limit error", err)
		}
	})
}

func TestFetchTorrentArchiveResponseValidation(t *testing.T) {
	cases := []struct {
		name        string
		archiveBody string
		wantErrSub  string
	}{
		{
			name:        "Ok with empty TorrentID",
			archiveBody: `{"Status":"Ok","TorrentID":""}`,
			wantErrSub:  "TorrentID",
		},
		{
			name:        "Ok with whitespace TorrentID",
			archiveBody: `{"Status":"Ok","TorrentID":"   "}`,
			wantErrSub:  "TorrentID",
		},
		{
			name:        "Ok with missing TorrentID",
			archiveBody: `{"Status":"Ok","ContainerID":1}`,
			wantErrSub:  "TorrentID",
		},
		{
			name:        "Error status with Error field",
			archiveBody: `{"Status":"Error","Error":"container full"}`,
			wantErrSub:  "container full",
		},
		{
			name:        "Error status with Message field",
			archiveBody: `{"Status":"Error","Message":"rate limited"}`,
			wantErrSub:  "rate limited",
		},
		{
			name:        "Error status with no message",
			archiveBody: `{"Status":"Error"}`,
			wantErrSub:  "unknown error",
		},
		{
			name:        "invalid JSON body",
			archiveBody: `<html>502</html>`,
			wantErrSub:  "decode fetch response",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var downloadHits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/archive.php":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(tc.archiveBody))
				case "/torrents.php":
					downloadHits.Add(1)
					http.Error(w, "should not download", http.StatusInternalServerError)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)

			cfg := newTestArchiverConfig(srv.URL)
			c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}

			_, err = c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
			if err == nil {
				t.Fatalf("FetchTorrent succeeded, want error containing %q", tc.wantErrSub)
			}
			if !strings.Contains(err.Error(), tc.wantErrSub) {
				t.Errorf("error = %q, want substring %q", err, tc.wantErrSub)
			}
			if got := downloadHits.Load(); got != 0 {
				t.Errorf("torrents.php received %d hits, want 0", got)
			}
		})
	}
}

func TestFetchTorrentPayloadValidation(t *testing.T) {
	validSingle := mustEncodeBencode(t, map[string]any{
		"info": map[string]any{
			"name":   "Good.Movie.mkv",
			"length": int64(512),
		},
	})

	invalidCases := []struct {
		name    string
		payload []byte
	}{
		{
			name:    "HTML error page",
			payload: []byte("<html><body>Not a torrent</body></html>"),
		},
		{
			name:    "empty payload",
			payload: []byte(""),
		},
		{
			name:    "truncated bencode",
			payload: []byte("d4:infod6:lengthi10"),
		},
		{
			name:    "missing info dictionary",
			payload: mustEncodeBencode(t, map[string]any{"announce": "http://tracker.invalid/announce"}),
		},
		{
			name:    "empty info name",
			payload: mustEncodeBencode(t, map[string]any{"info": map[string]any{"name": "", "length": int64(10)}}),
		},
		{
			name:    "whitespace info name",
			payload: mustEncodeBencode(t, map[string]any{"info": map[string]any{"name": "   ", "length": int64(10)}}),
		},
		{
			name:    "missing length and files",
			payload: mustEncodeBencode(t, map[string]any{"info": map[string]any{"name": "NoSize"}}),
		},
		{
			name:    "empty files list",
			payload: mustEncodeBencode(t, map[string]any{"info": map[string]any{"name": "EmptyFiles", "files": []map[string]any{}}}),
		},
		{
			name: "both length and files defined",
			payload: mustEncodeBencode(t, map[string]any{
				"info": map[string]any{
					"name":   "Ambiguous",
					"length": int64(100),
					"files":  []map[string]any{{"length": int64(100), "path": []string{"a.mkv"}}},
				},
			}),
		},
		{
			name: "both length and empty files defined",
			payload: mustEncodeBencode(t, map[string]any{
				"info": map[string]any{
					"name":   "AmbiguousEmptyFiles",
					"length": int64(100),
					"files":  []map[string]any{},
				},
			}),
		},
		{
			name: "multi-file entry missing length",
			payload: mustEncodeBencode(t, map[string]any{
				"info": map[string]any{
					"name":  "MissingFileLength",
					"files": []map[string]any{{"path": []string{"a.mkv"}}},
				},
			}),
		},
		{
			name: "single-file negative length",
			payload: mustEncodeBencode(t, map[string]any{
				"info": map[string]any{
					"name":   "NegSingle",
					"length": int64(-1),
				},
			}),
		},
		{
			name: "multi-file negative length",
			payload: mustEncodeBencode(t, map[string]any{
				"info": map[string]any{
					"name": "NegMulti",
					"files": []map[string]any{
						{"length": int64(100), "path": []string{"a.mkv"}},
						{"length": int64(-5), "path": []string{"b.srt"}},
					},
				},
			}),
		},
		{
			name:    "single-file length overflows int64",
			payload: []byte("d4:infod6:lengthi9223372036854775808e4:name12:OverflowFileee"),
		},
		{
			name: "multi-file sum overflows int64 by 1",
			payload: mustEncodeBencode(t, map[string]any{
				"info": map[string]any{
					"name": "OverflowMulti1",
					"files": []map[string]any{
						{"length": int64(math.MaxInt64), "path": []string{"a.mkv"}},
						{"length": int64(1), "path": []string{"b.mkv"}},
					},
				},
			}),
		},
		{
			name: "multi-file halves overflow int64",
			payload: mustEncodeBencode(t, map[string]any{
				"info": map[string]any{
					"name": "OverflowMultiHalves",
					"files": []map[string]any{
						{"length": int64(math.MaxInt64/2 + 1), "path": []string{"a.mkv"}},
						{"length": int64(math.MaxInt64/2 + 1), "path": []string{"b.mkv"}},
					},
				},
			}),
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/archive.php":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"Status":"Ok","TorrentID":"99"}`))
				case "/torrents.php":
					_, _ = w.Write(tc.payload)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)

			watchDir := t.TempDir()
			cfg := newTestArchiverConfig(srv.URL)
			cfg.Containers["movies"] = config.Container{Size: "5T", WatchDir: watchDir}

			c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}

			if err := c.FetchForContainer(t.Context(), "movies"); err == nil {
				t.Fatalf("FetchForContainer succeeded for invalid torrent (%s), want error", tc.name)
			}
			entries, err := os.ReadDir(watchDir)
			if err != nil {
				t.Fatalf("ReadDir: %v", err)
			}
			if len(entries) != 0 {
				t.Errorf("watchDir has %d files after invalid torrent, want 0", len(entries))
			}
		})
	}

	boundaryValidCases := []struct {
		name      string
		payload   []byte
		wantName  string
		wantTotal int64
	}{
		{
			name:      "valid torrent with trailing newline",
			payload:   append(bytes.Clone(validSingle), '\n'),
			wantName:  "Good.Movie.mkv",
			wantTotal: 512,
		},
		{
			name: "single-file zero length",
			payload: mustEncodeBencode(t, map[string]any{
				"info": map[string]any{
					"name":   "Zero.bin",
					"length": int64(0),
				},
			}),
			wantName:  "Zero.bin",
			wantTotal: 0,
		},
		{
			name: "single-file exact MaxInt64",
			payload: mustEncodeBencode(t, map[string]any{
				"info": map[string]any{
					"name":   "MaxSingle.bin",
					"length": int64(math.MaxInt64),
				},
			}),
			wantName:  "MaxSingle.bin",
			wantTotal: math.MaxInt64,
		},
		{
			name: "multi-file exact MaxInt64 boundary",
			payload: mustEncodeBencode(t, map[string]any{
				"info": map[string]any{
					"name": "MaxMulti",
					"files": []map[string]any{
						{"length": int64(math.MaxInt64 - 10), "path": []string{"a.bin"}},
						{"length": int64(10), "path": []string{"b.bin"}},
					},
				},
			}),
			wantName:  "MaxMulti",
			wantTotal: math.MaxInt64,
		},
	}

	for _, tc := range boundaryValidCases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/archive.php":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"Status":"Ok","TorrentID":"101"}`))
				case "/torrents.php":
					_, _ = w.Write(tc.payload)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)

			cfg := newTestArchiverConfig(srv.URL)
			c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}

			got, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
			if err != nil {
				t.Fatalf("FetchTorrent: %v", err)
			}
			if got.ID != "101" || got.Name != tc.wantName || got.TotalSize != tc.wantTotal {
				t.Errorf("got = {ID:%q Name:%q TotalSize:%d}, want {ID:101 Name:%q TotalSize:%d}", got.ID, got.Name, got.TotalSize, tc.wantName, tc.wantTotal)
			}
		})
	}
}

func FuzzParseTorrentMetadata(f *testing.F) {
	f.Add([]byte("d4:infod6:lengthi1024e4:name4:testee"))
	f.Add([]byte("d4:infod5:filesld6:lengthi10e4:pathl1:aee4:name3:diree"))
	f.Add([]byte("d4:infod6:lengthi-1e4:name3:negee"))
	f.Add([]byte("d4:infod6:lengthi9223372036854775808e4:name3:bigee"))
	f.Add([]byte("not bencode"))
	f.Add([]byte(""))

	f.Fuzz(func(t *testing.T, data []byte) {
		name1, size1, err1 := parseTorrentMetadata(data)
		name2, size2, err2 := parseTorrentMetadata(data)
		if (err1 == nil) != (err2 == nil) || name1 != name2 || size1 != size2 {
			t.Fatalf("non-deterministic parseTorrentMetadata: (%q,%d,%v) vs (%q,%d,%v)", name1, size1, err1, name2, size2, err2)
		}
		if err1 == nil {
			if size1 < 0 {
				t.Fatalf("parseTorrentMetadata returned negative total size %d", size1)
			}
			if strings.TrimSpace(name1) == "" {
				t.Fatalf("parseTorrentMetadata returned empty name %q", name1)
			}
		}
	})
}

func TestFetchTorrentAdditionalHardeningCases(t *testing.T) {
	validTorrent := mustEncodeBencode(t, map[string]any{
		"info": map[string]any{
			"name":   "Boundary.Movie.mkv",
			"length": int64(256),
		},
	})

	t.Run("exact maxArchiveResponseBytes succeeds and +1 fails", func(t *testing.T) {
		prefix := `{"Status":"Ok","TorrentID":"42"}`
		exactBody := append([]byte(prefix), bytes.Repeat([]byte(" "), int(maxArchiveResponseBytes)-len(prefix))...)
		overBody := append(bytes.Clone(exactBody), ' ')

		var serveOver atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive.php":
				w.Header().Set("Content-Type", "application/json")
				if serveOver.Load() {
					_, _ = w.Write(overBody)
				} else {
					_, _ = w.Write(exactBody)
				}
			case "/torrents.php":
				_, _ = w.Write(validTorrent)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		cfg := newTestArchiverConfig(srv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		if _, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"]); err != nil {
			t.Fatalf("FetchTorrent at exact limit failed: %v", err)
		}

		serveOver.Store(true)
		if _, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"]); err == nil {
			t.Fatal("FetchTorrent at limit+1 succeeded, want error")
		}
	})

	t.Run("Content-Length above limit is rejected without reading body", func(t *testing.T) {
		var bodyRead atomic.Bool
		hc := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/archive.php" {
					return &http.Response{
						StatusCode:    http.StatusOK,
						Status:        "200 OK",
						Header:        http.Header{"Content-Type": {"application/json"}},
						ContentLength: int64(len(`{"Status":"Ok","TorrentID":"42"}`)),
						Body:          io.NopCloser(strings.NewReader(`{"Status":"Ok","TorrentID":"42"}`)),
					}, nil
				}
				return &http.Response{
					StatusCode:    http.StatusOK,
					Status:        "200 OK",
					Header:        http.Header{"Content-Length": {strconv.FormatInt(maxTorrentBytes+1, 10)}},
					ContentLength: maxTorrentBytes + 1,
					Body: io.NopCloser(readerFunc(func(p []byte) (int, error) {
						bodyRead.Store(true)
						return 0, io.EOF
					})),
				}, nil
			}),
		}

		cfg := newTestArchiverConfig("https://ptp.test")
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithHTTPClient(hc))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		if _, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"]); err == nil {
			t.Fatal("FetchTorrent succeeded with oversized Content-Length, want error")
		}
		if bodyRead.Load() {
			t.Error("expected oversized Content-Length response to be rejected before reading body")
		}
	})

	t.Run("single injected HTTP client is reused across fetches", func(t *testing.T) {
		var roundTrips atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive.php":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Status":"Ok","TorrentID":"42"}`))
			case "/torrents.php":
				_, _ = w.Write(validTorrent)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		baseTransport := srv.Client().Transport
		hc := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				roundTrips.Add(1)
				return baseTransport.RoundTrip(req)
			}),
		}

		cfg := newTestArchiverConfig(srv.URL)
		c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithHTTPClient(hc))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		for range 2 {
			if _, err := c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"]); err != nil {
				t.Fatalf("FetchTorrent: %v", err)
			}
		}
		if got := roundTrips.Load(); got != 4 {
			t.Errorf("roundTrips = %d, want 4", got)
		}
	})

	t.Run("redirect scheme and port policy through FetchTorrent", func(t *testing.T) {
		cases := []struct {
			name    string
			origin  string
			target  string
			wantErr bool
		}{
			{name: "same origin with explicit default HTTPS port", origin: "https://ptp.test", target: "https://PTP.TEST:443/v2/archive.php", wantErr: false},
			{name: "default port HTTP to HTTPS upgrade", origin: "http://ptp.test", target: "https://ptp.test/v2/archive.php", wantErr: false},
			{name: "HTTPS to HTTP downgrade", origin: "https://ptp.test", target: "http://ptp.test/v2/archive.php", wantErr: true},
			{name: "non-HTTP scheme rejected", origin: "https://ptp.test", target: "ftp://ptp.test/v2/archive.php", wantErr: true},
			{name: "non-default port upgrade rejected", origin: "http://ptp.test:8080", target: "https://ptp.test:9443/v2/archive.php", wantErr: true},
			{name: "subdomain rejected", origin: "https://ptp.test", target: "https://cdn.ptp.test/v2/archive.php", wantErr: true},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var targetHits atomic.Int32
				hc := &http.Client{
					Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						switch req.URL.Path {
						case "/archive.php":
							return &http.Response{
								StatusCode: http.StatusFound,
								Status:     "302 Found",
								Header:     http.Header{"Location": {tc.target}},
								Body:       io.NopCloser(strings.NewReader("")),
								Request:    req,
							}, nil
						case "/v2/archive.php":
							targetHits.Add(1)
							return &http.Response{
								StatusCode: http.StatusOK,
								Status:     "200 OK",
								Header:     http.Header{"Content-Type": {"application/json"}},
								Body:       io.NopCloser(strings.NewReader(`{"Status":"Ok","TorrentID":"42"}`)),
								Request:    req,
							}, nil
						case "/torrents.php":
							return &http.Response{
								StatusCode: http.StatusOK,
								Status:     "200 OK",
								Body:       io.NopCloser(bytes.NewReader(validTorrent)),
								Request:    req,
							}, nil
						default:
							return &http.Response{
								StatusCode: http.StatusNotFound,
								Status:     "404 Not Found",
								Body:       io.NopCloser(strings.NewReader("")),
								Request:    req,
							}, nil
						}
					}),
				}

				cfg := newTestArchiverConfig(tc.origin)
				c, err := NewClient(t.Context(), cfg, "dev", "none", "unknown", WithHTTPClient(hc))
				if err != nil {
					t.Fatalf("NewClient: %v", err)
				}

				_, err = c.FetchTorrent(t.Context(), "movies", cfg.Containers["movies"])
				if (err != nil) != tc.wantErr {
					t.Errorf("FetchTorrent(%s -> %s) err = %v, wantErr = %v", tc.origin, tc.target, err, tc.wantErr)
				}
				if tc.wantErr && targetHits.Load() != 0 {
					t.Errorf("blocked redirect target received %d hits, want 0", targetHits.Load())
				}
			})
		}
	})
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) {
	return f(p)
}
