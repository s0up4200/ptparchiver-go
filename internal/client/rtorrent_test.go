package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	rtorrent "github.com/autobrr/go-rtorrent"
)

const rtorrentOneTorrentList = `<?xml version="1.0"?><methodResponse><params><param><value><array><data>
<value><array><data>
<value><string>movie</string></value>
<value><i8>1024</i8></value>
<value><string>ABCDEF</string></value>
<value><string>ptp-archive</string></value>
<value><string>/downloads</string></value>
<value><i8>1</i8></value>
<value><i8>0</i8></value>
<value><i8>0</i8></value>
<value><i8>0</i8></value>
<value><i8>0</i8></value>
<value><i8>0</i8></value>
</data></array></value>
</data></array></value></param></params></methodResponse>`

func TestRTorrentCountStalledTorrentsStopsWhenCanceledDuringStatus(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "d.multicall2") {
			w.Header().Set("Content-Type", "text/xml")
			_, _ = w.Write([]byte(rtorrentOneTorrentList))
			return
		}
		cancel()
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)

	rt := &RTorrentClient{client: rtorrent.NewClient(rtorrent.Config{Addr: srv.URL})}
	count, err := rt.CountStalledTorrents(ctx, "ptp-archive")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("CountStalledTorrents = %d, %v; want context.Canceled", count, err)
	}
}

type fakeRTorrentTorrent struct {
	hash       string
	label      string
	complete   int
	downRate   int
	statusFail bool
}

type fakeRTorrent struct {
	torrents     []fakeRTorrentTorrent
	statusHashes []string
	addBodies    []string
}

func newFakeRTorrent(t *testing.T, torrents ...fakeRTorrentTorrent) (*fakeRTorrent, *RTorrentClient) {
	t.Helper()
	fake := &fakeRTorrent{torrents: torrents}
	srv := httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(srv.Close)
	return fake, &RTorrentClient{client: rtorrent.NewClient(rtorrent.Config{Addr: srv.URL})}
}

func (f *fakeRTorrent) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	body := string(raw)
	w.Header().Set("Content-Type", "text/xml")
	switch {
	case strings.Contains(body, "d.multicall2"):
		var rows strings.Builder
		for _, torrent := range f.torrents {
			fmt.Fprintf(&rows, "<value><array><data>%s%s%s%s%s%s%s%s%s%s%s</data></array></value>",
				xmlString("movie"), xmlInt(1024), xmlString(torrent.hash), xmlString(torrent.label), xmlString("/downloads"),
				xmlInt(1), xmlInt(torrent.complete), xmlInt(0), xmlInt(0), xmlInt(0), xmlInt(0))
		}
		fmt.Fprint(w, xmlResponse(rows.String()))
	case strings.Contains(body, "system.multicall"):
		for _, torrent := range f.torrents {
			if !strings.Contains(body, torrent.hash) {
				continue
			}
			f.statusHashes = append(f.statusHashes, torrent.hash)
			if torrent.statusFail {
				http.Error(w, "status is gone", http.StatusInternalServerError)
				return
			}
			var results strings.Builder
			for _, value := range []int{torrent.complete, 0, torrent.downRate, 0, 0, 1024} {
				fmt.Fprintf(&results, "<value><array><data>%s</data></array></value>", xmlInt(value))
			}
			fmt.Fprint(w, xmlResponse(results.String()))
			return
		}
		http.Error(w, "unknown torrent", http.StatusInternalServerError)
	default:
		f.addBodies = append(f.addBodies, body)
		fmt.Fprint(w, xmlResponse(xmlInt(0)))
	}
}

func xmlResponse(values string) string {
	return `<?xml version="1.0"?><methodResponse><params><param><value><array><data>` +
		values + `</data></array></value></param></params></methodResponse>`
}

func xmlString(value string) string { return "<value><string>" + value + "</string></value>" }

func xmlInt(value int) string { return fmt.Sprintf("<value><i8>%d</i8></value>", value) }

func TestRTorrentCountStalledTorrentsCountsIncompleteTorrentsThatDoNotDownload(t *testing.T) {
	fake, rt := newFakeRTorrent(t,
		fakeRTorrentTorrent{hash: "AAAA01", label: "ptp-archive"},
		fakeRTorrentTorrent{hash: "AAAA02", label: "ptp-archive", downRate: 4096},
		fakeRTorrentTorrent{hash: "AAAA03", label: "ptp-archive", complete: 1},
		fakeRTorrentTorrent{hash: "AAAA04", label: "elsewhere"},
	)

	count, err := rt.CountStalledTorrents(t.Context(), "ptp-archive")

	if err != nil || count != 1 {
		t.Fatalf("CountStalledTorrents = %d, %v; want 1, nil", count, err)
	}
	if want := []string{"AAAA01", "AAAA02"}; !slices.Equal(fake.statusHashes, want) {
		t.Errorf("status was read for %v, want only the incomplete torrents of the category %v", fake.statusHashes, want)
	}
}

func TestRTorrentCountStalledTorrentsReportsAStatusFailure(t *testing.T) {
	_, rt := newFakeRTorrent(t,
		fakeRTorrentTorrent{hash: "AAAA01", label: "ptp-archive"},
		fakeRTorrentTorrent{hash: "AAAA02", label: "ptp-archive", statusFail: true},
	)

	count, err := rt.CountStalledTorrents(t.Context(), "ptp-archive")

	if err == nil {
		t.Fatalf("CountStalledTorrents = %d, nil; want an error", count)
	}
}

func TestRTorrentAddTorrentSetsALabelOnlyForACategory(t *testing.T) {
	tests := []struct {
		name      string
		category  string
		wantLabel bool
	}{
		{name: "a category is sent as the label", category: "ptp-archive", wantLabel: true},
		{name: "no category sends no label"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, rt := newFakeRTorrent(t)

			if err := rt.AddTorrent(t.Context(), []byte("d4:infod4:name1:aee"), "a", AddOptions{Category: tt.category}); err != nil {
				t.Fatalf("AddTorrent error = %v", err)
			}

			if len(fake.addBodies) != 1 {
				t.Fatalf("rTorrent got %d add calls, want 1", len(fake.addBodies))
			}
			if got := strings.Contains(fake.addBodies[0], "d.custom1.set"); got != tt.wantLabel {
				t.Errorf("add call sets a label = %v, want %v", got, tt.wantLabel)
			}
		})
	}
}
