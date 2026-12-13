package client

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/rs/zerolog"
)

func newTestWatchDir(t *testing.T) (*WatchDirClient, string, string) {
	t.Helper()
	parent := t.TempDir()
	watchDir := filepath.Join(parent, "watch")
	wd, err := NewWatchDirClient(watchDir, zerolog.Nop())
	if err != nil {
		t.Fatalf("NewWatchDirClient: %v", err)
	}
	return wd, parent, watchDir
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestWatchDirAddTorrentWritesNamedFile(t *testing.T) {
	tests := []struct {
		name     string
		torrent  string
		id       string
		wantFile string
	}{
		{name: "plain name", torrent: "Some.Movie.2024.1080p", id: "12345", wantFile: "Some.Movie.2024.1080p.12345.torrent"},
		{name: "traversal name", torrent: "../../etc/passwd", id: "7", wantFile: "_._etc_passwd.7.torrent"},
		{name: "windows separators and reserved characters", torrent: `C:\a\b:c*?"<>|`, id: "8", wantFile: "C__a_b_c______.8.torrent"},
		{name: "control characters", torrent: "bad\x00name\n\x7f", id: "9", wantFile: "bad_name__.9.torrent"},
		{name: "empty after sanitizing", torrent: " ... ", id: "10", wantFile: "torrent.10.torrent"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wd, parent, watchDir := newTestWatchDir(t)
			data := []byte("d4:infod4:name1:aee")

			if err := wd.AddTorrent(t.Context(), data, tt.torrent, AddOptions{TorrentID: tt.id}); err != nil {
				t.Fatalf("AddTorrent: %v", err)
			}

			if got := dirNames(t, watchDir); !slices.Equal(got, []string{tt.wantFile}) {
				t.Fatalf("watch dir holds %v, want only %q", got, tt.wantFile)
			}
			if got := dirNames(t, parent); !slices.Equal(got, []string{"watch"}) {
				t.Fatalf("parent of watch dir holds %v, want only the watch dir", got)
			}
			got, err := os.ReadFile(filepath.Join(watchDir, tt.wantFile))
			if err != nil {
				t.Fatalf("read saved torrent: %v", err)
			}
			if !bytes.Equal(got, data) {
				t.Errorf("saved torrent = %q, want %q", got, data)
			}
		})
	}
}

func TestWatchDirAddTorrentRequiresTorrentID(t *testing.T) {
	wd, _, watchDir := newTestWatchDir(t)
	if err := wd.AddTorrent(t.Context(), []byte("x"), "name", AddOptions{TorrentID: "  "}); err == nil {
		t.Fatal("AddTorrent without a torrent ID succeeded, want error")
	}
	if got := dirNames(t, watchDir); len(got) != 0 {
		t.Fatalf("watch dir holds %v, want it empty", got)
	}
}

func TestWatchDirAddTorrentRefusesExistingFile(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(map[bool]string{false: "hard link", true: "rename fallback"}[fallback], func(t *testing.T) {
			wd, _, watchDir := newTestWatchDir(t)
			if fallback {
				forceLinkFailure(wd)
			}
			target := filepath.Join(watchDir, "movie.1.torrent")
			if err := os.WriteFile(target, []byte("original"), 0o644); err != nil {
				t.Fatalf("seed existing file: %v", err)
			}

			err := wd.AddTorrent(t.Context(), []byte("replacement"), "movie", AddOptions{TorrentID: "1"})
			if !errors.Is(err, os.ErrExist) {
				t.Fatalf("AddTorrent error = %v, want os.ErrExist", err)
			}
			got, readErr := os.ReadFile(target)
			if readErr != nil {
				t.Fatalf("read existing file: %v", readErr)
			}
			if string(got) != "original" {
				t.Errorf("existing file now holds %q, want it untouched", got)
			}
			if names := dirNames(t, watchDir); !slices.Equal(names, []string{"movie.1.torrent"}) {
				t.Errorf("watch dir holds %v, want only the existing file", names)
			}
		})
	}
}

func TestWatchDirAddTorrentRefusesSymlinkTarget(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(map[bool]string{false: "hard link", true: "rename fallback"}[fallback], func(t *testing.T) {
			wd, parent, watchDir := newTestWatchDir(t)
			if fallback {
				forceLinkFailure(wd)
			}
			outside := filepath.Join(parent, "outside.txt")
			if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
				t.Fatalf("seed outside file: %v", err)
			}
			link := filepath.Join(watchDir, "movie.1.torrent")
			if err := os.Symlink(outside, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}

			err := wd.AddTorrent(t.Context(), []byte("payload"), "movie", AddOptions{TorrentID: "1"})
			if !errors.Is(err, os.ErrExist) {
				t.Fatalf("AddTorrent error = %v, want os.ErrExist", err)
			}
			got, readErr := os.ReadFile(outside)
			if readErr != nil {
				t.Fatalf("read outside file: %v", readErr)
			}
			if string(got) != "outside" {
				t.Errorf("file behind symlink now holds %q, want it untouched", got)
			}
			info, statErr := os.Lstat(link)
			if statErr != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Errorf("symlink at target was replaced (lstat %v, %v)", info, statErr)
			}
		})
	}
}

func TestWatchDirAddTorrentRenameFallback(t *testing.T) {
	wd, _, watchDir := newTestWatchDir(t)
	forceLinkFailure(wd)

	if err := wd.AddTorrent(t.Context(), []byte("payload"), "movie", AddOptions{TorrentID: "2"}); err != nil {
		t.Fatalf("AddTorrent: %v", err)
	}
	if got := dirNames(t, watchDir); !slices.Equal(got, []string{"movie.2.torrent"}) {
		t.Fatalf("watch dir holds %v, want only movie.2.torrent", got)
	}
}

func forceLinkFailure(wd *WatchDirClient) {
	wd.link = func(*os.Root, string, string) error { return errors.New("operation not supported") }
}

func FuzzWatchFileName(f *testing.F) {
	f.Add("Some.Movie.2024.1080p", "12345")
	f.Add("../../etc/passwd", "1")
	f.Add(`..\..\windows\system32`, "../2")
	f.Add("CON", "3")
	f.Add("nul .", "4")
	f.Add("\x00\x01\x1f\x7f\u0085\u202e", "5")
	f.Add(strings.Repeat("é", 400), strings.Repeat("9", 100))
	f.Add("\xff\xfe", "6")

	f.Fuzz(func(t *testing.T, name, id string) {
		got, err := watchFileName(name, id)
		if strings.Trim(id, ". ") == "" {
			if err == nil {
				t.Fatalf("watchFileName(%q, %q) = %q, want error for an id with no usable characters", name, id, got)
			}
			return
		}
		if err != nil {
			t.Fatalf("watchFileName(%q, %q): %v", name, id, err)
		}
		if !strings.HasSuffix(got, ".torrent") {
			t.Errorf("%q does not end in .torrent", got)
		}
		if strings.ContainsAny(got, `/\`) || filepath.Base(got) != got {
			t.Errorf("%q is not a single path element", got)
		}
		if !filepath.IsLocal(got) {
			t.Errorf("%q is not a local path", got)
		}
		if strings.Contains(got, "..") {
			t.Errorf("%q contains ..", got)
		}
		if strings.HasPrefix(got, ".") {
			t.Errorf("%q is a hidden file", got)
		}
		if len(got) > 255 {
			t.Errorf("%q is %d bytes, want at most 255", got, len(got))
		}
		if !utf8.ValidString(got) {
			t.Errorf("%q is not valid UTF-8", got)
		}
		if i := strings.IndexFunc(got, unicode.IsControl); i >= 0 {
			t.Errorf("%q has a control character at byte %d", got, i)
		}
		if strings.ContainsAny(got, `:*?"<>|`) {
			t.Errorf("%q has a character that Windows rejects", got)
		}
	})
}

func TestWatchDirAddTorrentStopsWhenContextIsCanceled(t *testing.T) {
	wd, _, watchDir := newTestWatchDir(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := wd.AddTorrent(ctx, []byte("payload"), "movie", AddOptions{TorrentID: "1"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("AddTorrent error = %v, want context.Canceled", err)
	}
	if names := dirNames(t, watchDir); len(names) != 0 {
		t.Errorf("watch directory holds %v after cancel, want nothing", names)
	}
}
