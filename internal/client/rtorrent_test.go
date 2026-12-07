package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
