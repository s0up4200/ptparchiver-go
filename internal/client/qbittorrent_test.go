package client

import (
	"cmp"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"

	"github.com/s0up4200/ptparchiver-go/internal/config"
)

type fakeQBit struct {
	mu        sync.Mutex
	addForms  []map[string]string
	freeSpace int64
	leftBytes []int64
	addStatus int
	addJSON   string
	addText   string
}

func newFakeQBit(t *testing.T, f *fakeQBit) *QBitClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/sync/maindata":
			w.Header().Set("Content-Type", "application/json")
			torrents := make([]string, len(f.leftBytes))
			for i, left := range f.leftBytes {
				torrents[i] = fmt.Sprintf(`"hash%d":{"amount_left":%d}`, i, left)
			}
			_, _ = fmt.Fprintf(w, `{"rid":1,"torrents":{%s},"server_state":{"free_space_on_disk":%d}}`, strings.Join(torrents, ","), f.freeSpace)
		case "/api/v2/torrents/add":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("parse add form: %v", err)
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			form := map[string]string{}
			for k, v := range r.MultipartForm.Value {
				form[k] = strings.Join(v, "|")
			}
			if len(r.MultipartForm.File["torrents"]) != 1 {
				t.Errorf("add request carried %d torrent files, want 1", len(r.MultipartForm.File["torrents"]))
			}
			f.mu.Lock()
			f.addForms = append(f.addForms, form)
			f.mu.Unlock()
			if f.addStatus != 0 {
				w.WriteHeader(f.addStatus)
				return
			}
			if f.addJSON != "" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(f.addJSON))
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=UTF-8")
			_, _ = w.Write([]byte(cmp.Or(f.addText, "Ok.")))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	qb, err := NewQBitClient(t.Context(), config.QBitConfig{URL: srv.URL, Username: "admin", Password: "secret"}, zerolog.Nop())
	if err != nil {
		t.Fatalf("NewQBitClient: %v", err)
	}
	return qb
}

func (f *fakeQBit) forms() []map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.addForms)
}

func TestQBitAddTorrentSendsOptions(t *testing.T) {
	tests := []struct {
		name        string
		opts        AddOptions
		wantTags    string
		wantHasTags bool
		wantCat     string
		wantPaused  string
	}{
		{
			name:        "trimmed tags without empty entries",
			opts:        AddOptions{Category: "ptp-archive", Tags: []string{" archive ", "", "  ", "ptp"}},
			wantTags:    "archive,ptp",
			wantHasTags: true,
			wantCat:     "ptp-archive",
			wantPaused:  "false",
		},
		{
			name:        "only blank tags sends no tags field",
			opts:        AddOptions{Tags: []string{" ", ""}, Paused: true},
			wantHasTags: false,
			wantPaused:  "true",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeQBit{}
			qb := newFakeQBit(t, fake)

			if err := qb.AddTorrent(t.Context(), []byte("d4:infod4:name1:aee"), "a", tt.opts); err != nil {
				t.Fatalf("AddTorrent: %v", err)
			}

			forms := fake.forms()
			if len(forms) != 1 {
				t.Fatalf("got %d add requests, want 1", len(forms))
			}
			form := forms[0]
			tags, hasTags := form["tags"]
			if hasTags != tt.wantHasTags || tags != tt.wantTags {
				t.Errorf("tags = %q (present %v), want %q (present %v)", tags, hasTags, tt.wantTags, tt.wantHasTags)
			}
			if got := form["category"]; got != tt.wantCat {
				t.Errorf("category = %q, want %q", got, tt.wantCat)
			}
			if got := form["paused"]; got != tt.wantPaused {
				t.Errorf("paused = %q, want %q", got, tt.wantPaused)
			}
			if got := form["stopped"]; got != tt.wantPaused {
				t.Errorf("stopped = %q, want %q", got, tt.wantPaused)
			}
		})
	}
}

func TestQBitAddTorrentReportsFailures(t *testing.T) {
	tests := []struct {
		name    string
		fake    *fakeQBit
		wantErr string
	}{
		{
			name:    "json response with failures",
			fake:    &fakeQBit{addJSON: `{"success_count":0,"pending_count":0,"failure_count":1,"added_torrent_ids":[]}`},
			wantErr: "failed to add 1 torrent",
		},
		{
			name:    "plain-text Fails. from qBittorrent before 5.2",
			fake:    &fakeQBit{addText: "Fails."},
			wantErr: "Fails.",
		},
		{
			name:    "unsupported media type",
			fake:    &fakeQBit{addStatus: http.StatusUnsupportedMediaType},
			wantErr: "torrent file not valid",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := newFakeQBit(t, tt.fake)
			err := qb.AddTorrent(t.Context(), []byte("d4:infod4:name1:aee"), "a", AddOptions{})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("AddTorrent error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}

	t.Run("json response without failures succeeds", func(t *testing.T) {
		qb := newFakeQBit(t, &fakeQBit{addJSON: `{"success_count":1,"pending_count":0,"failure_count":0,"added_torrent_ids":["abc"]}`})
		if err := qb.AddTorrent(t.Context(), []byte("d4:infod4:name1:aee"), "a", AddOptions{}); err != nil {
			t.Fatalf("AddTorrent: %v", err)
		}
	})
}

func TestQBitGetFreeSpace(t *testing.T) {
	tests := []struct {
		name      string
		reading   int64
		leftBytes []int64
		want      uint64
		wantErr   bool
	}{
		{name: "positive", reading: 5 << 30, want: 5 << 30},
		{name: "zero is a valid reading", reading: 0, want: 0},
		{name: "negative is an error", reading: -1, wantErr: true},
		{name: "bytes that torrents still have to download are taken off", reading: 5 << 30, leftBytes: []int64{1 << 30, 0, 2 << 30}, want: 2 << 30},
		{name: "more left to download than is free leaves nothing", reading: 1 << 30, leftBytes: []int64{2 << 30}, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := newFakeQBit(t, &fakeQBit{freeSpace: tt.reading, leftBytes: tt.leftBytes})
			got, err := qb.GetFreeSpace(t.Context())
			if tt.wantErr {
				if err == nil {
					t.Fatalf("GetFreeSpace = %d, nil; want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("GetFreeSpace: %v", err)
			}
			if got != tt.want {
				t.Errorf("GetFreeSpace = %d, want %d", got, tt.want)
			}
		})
	}
}
