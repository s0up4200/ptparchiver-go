package rig_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

type brokenStatusRTorrent struct {
	t      *testing.T
	server *httptest.Server
	adds   atomic.Int32
}

func newBrokenStatusRTorrent(t *testing.T, label string) *brokenStatusRTorrent {
	t.Helper()
	fake := &brokenStatusRTorrent{t: t}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/xml")
		switch {
		case strings.Contains(string(body), "system.multicall"):
			http.Error(w, "the status of the torrent cannot be read", http.StatusInternalServerError)
		case strings.Contains(string(body), "d.multicall2"):
			row := "<value><string>incomplete</string></value><value><i8>1048576</i8></value>" +
				"<value><string>0123456789ABCDEF0123456789ABCDEF01234567</string></value>" +
				"<value><string>" + label + "</string></value><value><string>/downloads</string></value>" +
				strings.Repeat("<value><i8>0</i8></value>", 6)
			fmt.Fprint(w, xmlRPCAnswer("<value><array><data><value><array><data>"+row+"</data></array></value></data></array></value>"))
		case strings.Contains(string(body), "load.raw"):
			fake.adds.Add(1)
			fmt.Fprint(w, xmlRPCAnswer("<value><i8>0</i8></value>"))
		default:
			fmt.Fprint(w, xmlRPCAnswer("<value><string>rig</string></value>"))
		}
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func xmlRPCAnswer(value string) string {
	return `<?xml version="1.0"?><methodResponse><params><param>` + value + `</param></params></methodResponse>`
}

func (f *brokenStatusRTorrent) Target() rig.Target {
	return rig.Target{
		Clients:   fmt.Sprintf("rtorrent:\n  rig:\n    url: %s/RPC2\n", f.server.URL),
		Container: "client: rig",
	}
}

func (f *brokenStatusRTorrent) Put(rig.Torrent, rig.Placement) {
	f.t.Helper()
	f.t.Fatal("the rTorrent with a broken status holds one torrent from its start")
}

func (f *brokenStatusRTorrent) Torrent(rig.Torrent) rig.TorrentState {
	f.t.Helper()
	f.t.Fatal("the rTorrent with a broken status reports no torrent state")
	return rig.TorrentState{}
}

func TestFetchStopsWhenRTorrentCannotReportTheStatusOfATorrent(t *testing.T) {
	t.Parallel()
	client := newBrokenStatusRTorrent(t, "rig-stalled")
	ptp := rig.NewFakePTP(t)
	ptp.Script("films", rig.Assign("4242", declaredTorrent(t, 1<<20)))

	result := rig.Fetch(t, clientConfig(t, ptp, client, "category: rig-stalled", "maxStalled: 2"), "films")

	if result.ExitCode == 0 {
		t.Error("exit code = 0, want an error")
	}
	if fetches := ptp.RequestsTo("/archive.php"); len(fetches) != 0 {
		t.Errorf("PTP got %d fetch requests, want none", len(fetches))
	}
	if adds := client.adds.Load(); adds != 0 {
		t.Errorf("rTorrent got %d adds, want none", adds)
	}
}
