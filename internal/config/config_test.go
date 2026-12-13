package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.yaml.in/yaml/v3"
)

func validConfigYAML() string {
	return `
apiUser: test-user
apiKey: test-key
qbittorrent:
  qbit-local:
    url: http://127.0.0.1:8080
    username: admin
    password: secret
containers:
  main:
    size: 5T
    client: qbit-local
`
}

func TestParseAppliesDefaultsAndTrimsBaseURL(t *testing.T) {
	t.Run("omitted defaults", func(t *testing.T) {
		var logs bytes.Buffer
		cfg, err := Parse([]byte(validConfigYAML()), zerolog.New(&logs))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if got := cfg.BaseURL.String(); got != DefaultBaseURL {
			t.Errorf("BaseURL = %q, want %q", got, DefaultBaseURL)
		}
		if cfg.FetchSleep != MinFetchSleep*time.Second {
			t.Errorf("FetchSleep = %v, want %v", cfg.FetchSleep, MinFetchSleep*time.Second)
		}
		if cfg.Interval != DefaultInterval {
			t.Errorf("Interval = %d, want %d", cfg.Interval, DefaultInterval)
		}
		if logs.Len() != 0 {
			t.Errorf("unexpected warnings for omitted defaults: %s", logs.String())
		}
	})

	for _, tt := range []struct {
		name    string
		baseURL string
		want    string
	}{
		{name: "trims trailing slashes from baseUrl", baseURL: "https://example.test/ptp///", want: "https://example.test/ptp"},
		{name: "drops the query and the fragment of baseUrl", baseURL: "'https://example.test/ptp?key=1#top'", want: "https://example.test/ptp"},
		{name: "accepts an http baseUrl with a port", baseURL: "http://127.0.0.1:8080", want: "http://127.0.0.1:8080"},
		{name: "accepts a scheme in upper case", baseURL: "HTTPS://example.test", want: "https://example.test"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			yml := validConfigYAML() + "baseUrl: " + tt.baseURL + "\n"
			cfg, err := Parse([]byte(yml), zerolog.Nop())
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got := cfg.BaseURL.String(); got != tt.want {
				t.Errorf("BaseURL = %q, want %q", got, tt.want)
			}
		})
	}

	for _, baseURL := range []string{"ftp://example.test", "example.test", "https://", "'http://exa mple.test'", "'https://example.test/%zz'"} {
		t.Run("rejects the baseUrl "+baseURL, func(t *testing.T) {
			yml := validConfigYAML() + "baseUrl: " + baseURL + "\n"
			_, err := Parse([]byte(yml), zerolog.Nop())
			if err == nil || !strings.Contains(err.Error(), "baseUrl") {
				t.Fatalf("Parse error = %v, want one that names baseUrl", err)
			}
		})
	}

	t.Run("rejects slash-only baseUrl", func(t *testing.T) {
		yml := validConfigYAML() + "baseUrl: ///\n"
		if _, err := Parse([]byte(yml), zerolog.Nop()); err == nil {
			t.Fatal("Parse succeeded for slash-only baseUrl, want error")
		}
	})
}

func TestParseFetchSleepClampingAndValidation(t *testing.T) {
	for _, value := range []string{"0", "1", "4"} {
		t.Run("clamps "+value+" to 5 with warning", func(t *testing.T) {
			var logs bytes.Buffer
			yml := validConfigYAML() + "fetchSleep: " + value + "\n"
			cfg, err := Parse([]byte(yml), zerolog.New(&logs))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if cfg.FetchSleep != MinFetchSleep*time.Second {
				t.Errorf("FetchSleep = %v, want %v", cfg.FetchSleep, MinFetchSleep*time.Second)
			}
			if !strings.Contains(logs.String(), `"level":"warn"`) {
				t.Errorf("expected warning log, got: %s", logs.String())
			}
		})
	}

	t.Run("keeps 5 or higher without warning", func(t *testing.T) {
		var logs bytes.Buffer
		yml := validConfigYAML() + "fetchSleep: 12\n"
		cfg, err := Parse([]byte(yml), zerolog.New(&logs))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if cfg.FetchSleep != 12*time.Second {
			t.Errorf("FetchSleep = %v, want 12s", cfg.FetchSleep)
		}
		if logs.Len() != 0 {
			t.Errorf("unexpected warning: %s", logs.String())
		}
	})

	t.Run("rejects negative fetchSleep", func(t *testing.T) {
		yml := validConfigYAML() + "fetchSleep: -1\n"
		_, err := Parse([]byte(yml), zerolog.Nop())
		if err == nil {
			t.Fatal("Parse succeeded for negative fetchSleep, want error")
		}
		if !strings.Contains(err.Error(), "fetchSleep") {
			t.Errorf("error = %q, want mention of fetchSleep", err)
		}
	})
}

func TestParseValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name: "missing apiUser",
			yaml: `
apiKey: secret
containers:
  watch:
    size: 1T
    watchDir: /tmp/watch
`,
			wantErr: "apiUser",
		},
		{
			name: "whitespace apiUser",
			yaml: `
apiUser: "   "
apiKey: secret
containers:
  watch:
    size: 1T
    watchDir: /tmp/watch
`,
			wantErr: "apiUser",
		},
		{
			name: "missing apiKey",
			yaml: `
apiUser: user
containers:
  watch:
    size: 1T
    watchDir: /tmp/watch
`,
			wantErr: "apiKey",
		},
		{
			name: "no containers",
			yaml: `
apiUser: user
apiKey: secret
`,
			wantErr: "container",
		},
		{
			name: "empty containers map",
			yaml: `
apiUser: user
apiKey: secret
containers: {}
`,
			wantErr: "container",
		},
		{
			name: "duplicate client across qbittorrent and rtorrent",
			yaml: `
apiUser: user
apiKey: secret
qbittorrent:
  shared:
    url: http://127.0.0.1:8080
rtorrent:
  shared:
    url: http://127.0.0.1:8081
containers:
  watch:
    size: 1T
    watchDir: /tmp/watch
`,
			wantErr: "shared",
		},
		{
			name: "duplicate client across qbittorrent and deluge",
			yaml: `
apiUser: user
apiKey: secret
qbittorrent:
  shared:
    url: http://127.0.0.1:8080
deluge:
  shared:
    host: 127.0.0.1
    port: 58846
containers:
  watch:
    size: 1T
    watchDir: /tmp/watch
`,
			wantErr: "shared",
		},
		{
			name: "duplicate client across rtorrent and deluge",
			yaml: `
apiUser: user
apiKey: secret
rtorrent:
  shared:
    url: http://127.0.0.1:8081
deluge:
  shared:
    host: 127.0.0.1
    port: 58846
containers:
  watch:
    size: 1T
    watchDir: /tmp/watch
`,
			wantErr: "shared",
		},
		{
			name: "deluge port zero",
			yaml: `
apiUser: user
apiKey: secret
deluge:
  d1:
    host: 127.0.0.1
    port: 0
containers:
  c1:
    size: 1T
    client: d1
`,
			wantErr: "port",
		},
		{
			name: "deluge port negative",
			yaml: `
apiUser: user
apiKey: secret
deluge:
  d1:
    host: 127.0.0.1
    port: -5
containers:
  c1:
    size: 1T
    client: d1
`,
			wantErr: "port",
		},
		{
			name: "deluge port above 65535",
			yaml: `
apiUser: user
apiKey: secret
deluge:
  d1:
    host: 127.0.0.1
    port: 65536
containers:
  c1:
    size: 1T
    client: d1
`,
			wantErr: "port",
		},
		{
			name: "container with neither client nor watchDir",
			yaml: `
apiUser: user
apiKey: secret
containers:
  orphan:
    size: 1T
`,
			wantErr: "orphan",
		},
		{
			name: "container with unknown client",
			yaml: `
apiUser: user
apiKey: secret
qbittorrent:
  qbit-local:
    url: http://127.0.0.1:8080
containers:
  main:
    size: 1T
    client: missing-client
`,
			wantErr: "missing-client",
		},
		{
			name: "container with watchDir and unknown client",
			yaml: `
apiUser: user
apiKey: secret
containers:
  main:
    size: 1T
    client: missing-client
    watchDir: /tmp/watch
`,
			wantErr: "missing-client",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml), zerolog.Nop())
			if err == nil {
				t.Fatalf("Parse succeeded, want error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestParseDelugePortBoundaries(t *testing.T) {
	for _, port := range []string{"1", "58846", "65535"} {
		t.Run("port "+port, func(t *testing.T) {
			yml := `
apiUser: user
apiKey: secret
deluge:
  d1:
    host: 127.0.0.1
    port: ` + port + `
containers:
  c1:
    size: 1T
    client: d1
`
			if _, err := Parse([]byte(yml), zerolog.Nop()); err != nil {
				t.Fatalf("Parse failed for valid Deluge port %s: %v", port, err)
			}
		})
	}
}

func TestParseWarnsWhenContainerSetsBothClientAndWatchDir(t *testing.T) {
	yml := `
apiUser: user
apiKey: secret
qbittorrent:
  qbit-local:
    url: http://127.0.0.1:8080
containers:
  both:
    size: 1T
    client: qbit-local
    watchDir: /tmp/watch
`
	var logs bytes.Buffer
	cfg, err := Parse([]byte(yml), zerolog.New(&logs))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got, want := cfg.Containers["both"].Target, (WatchDirTarget{Path: "/tmp/watch"}); got != want {
		t.Errorf("Target = %#v, want %#v", got, want)
	}
	gotLogs := logs.String()
	if !strings.Contains(gotLogs, `"level":"warn"`) || !strings.Contains(gotLogs, "watchDir") {
		t.Errorf("expected warning mentioning watchDir, got: %s", gotLogs)
	}
}

func TestResolveInterval(t *testing.T) {
	cases := []struct {
		name          string
		flagChanged   bool
		flagMinutes   int
		configMinutes int
		want          time.Duration
		wantErr       bool
	}{
		{
			name:          "CLI flag overrides config",
			flagChanged:   true,
			flagMinutes:   15,
			configMinutes: 45,
			want:          15 * time.Minute,
		},
		{
			name:          "explicit CLI default overrides config",
			flagChanged:   true,
			flagMinutes:   360,
			configMinutes: 45,
			want:          360 * time.Minute,
		},
		{
			name:          "config used when flag not set",
			flagChanged:   false,
			flagMinutes:   360,
			configMinutes: 45,
			want:          45 * time.Minute,
		},
		{
			name:          "default used when config has default",
			flagChanged:   false,
			flagMinutes:   999,
			configMinutes: DefaultInterval,
			want:          360 * time.Minute,
		},
		{
			name:          "CLI flag overrides invalid config interval",
			flagChanged:   true,
			flagMinutes:   30,
			configMinutes: 0,
			want:          30 * time.Minute,
		},
		{
			name:          "max safe minutes accepted",
			flagChanged:   true,
			flagMinutes:   153722867,
			configMinutes: 360,
			want:          153722867 * time.Minute,
		},
		{
			name:          "zero CLI flag rejected",
			flagChanged:   true,
			flagMinutes:   0,
			configMinutes: 360,
			wantErr:       true,
		},
		{
			name:          "negative CLI flag rejected",
			flagChanged:   true,
			flagMinutes:   -5,
			configMinutes: 360,
			wantErr:       true,
		},
		{
			name:          "overflowing CLI flag rejected",
			flagChanged:   true,
			flagMinutes:   153722868,
			configMinutes: 360,
			wantErr:       true,
		},
		{
			name:          "zero config interval rejected",
			flagChanged:   false,
			flagMinutes:   360,
			configMinutes: 0,
			wantErr:       true,
		},
		{
			name:          "negative config interval rejected",
			flagChanged:   false,
			flagMinutes:   360,
			configMinutes: -1,
			wantErr:       true,
		},
		{
			name:          "overflowing config interval rejected",
			flagChanged:   false,
			flagMinutes:   360,
			configMinutes: 153722868,
			wantErr:       true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveInterval(tc.flagChanged, tc.flagMinutes, tc.configMinutes)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ResolveInterval = %v, want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveInterval: %v", err)
			}
			if got != tc.want {
				t.Errorf("ResolveInterval = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfigYAML()), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cfg, err := Load(path, zerolog.Nop())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.BaseURL.String(); got != DefaultBaseURL {
		t.Errorf("BaseURL = %q, want %q", got, DefaultBaseURL)
	}

	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml"), zerolog.Nop()); err == nil {
		t.Fatal("Load succeeded for missing file, want error")
	}
}

func TestInitFilePermissionsAndParseableSample(t *testing.T) {
	base := t.TempDir()
	nestedDir := filepath.Join(base, "a", "b")
	path := filepath.Join(nestedDir, "config.yaml")

	if err := InitFile(path); err != nil {
		t.Fatalf("InitFile: %v", err)
	}

	if runtime.GOOS != "windows" {
		for _, dir := range []string{filepath.Join(base, "a"), nestedDir} {
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("Stat(%s): %v", dir, err)
			}
			if got := info.Mode().Perm(); got != 0o700 {
				t.Errorf("dir %s mode = %04o, want 0700", dir, got)
			}
		}

		fileInfo, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat(%s): %v", path, err)
		}
		if got := fileInfo.Mode().Perm(); got != 0o600 {
			t.Errorf("file mode = %04o, want 0600", got)
		}
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	withCreds := strings.Replace(string(raw), `apiKey: ""`, `apiKey: test-key`, 1)
	withCreds = strings.Replace(withCreds, `apiUser: ""`, `apiUser: test-user`, 1)
	var logs bytes.Buffer
	sample, err := Parse([]byte(withCreds), zerolog.New(&logs))
	if err != nil {
		t.Fatalf("Parse sample with credentials: %v", err)
	}
	if logs.Len() != 0 {
		t.Errorf("unexpected warnings for sample config: %s", logs.String())
	}
	wantTargets := map[string]Target{
		"qbit-container":     QBittorrentTarget{Name: "qbit-local", URL: "http://localhost:8080", Username: "admin", Password: "adminadmin"},
		"rtorrent-container": RTorrentTarget{Name: "rtorrent-remote", URL: "http://mydomain.com/rutorrent/plugins/httprpc/action.php"},
		"deluge-container":   DelugeTarget{Name: "deluge-local", Host: "localhost", Port: 58846, Username: "admin", Password: "adminadmin"},
		"watch-container":    WatchDirTarget{Path: "/path/to/watch/directory"},
	}
	if len(sample.Containers) != len(wantTargets) {
		t.Errorf("the sample holds %d containers, want %d", len(sample.Containers), len(wantTargets))
	}
	for name, want := range wantTargets {
		if got := sample.Containers[name].Target; got != want {
			t.Errorf("target of %s = %#v, want %#v", name, got, want)
		}
	}
}

func TestInitFileRefusesOverwriteAndIsExclusiveUnderConcurrency(t *testing.T) {
	t.Run("does not overwrite existing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		original := []byte("existing: true\n")
		if err := os.WriteFile(path, original, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		err := InitFile(path)
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("InitFile error = %v, want os.ErrExist", err)
		}

		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		if !bytes.Equal(after, original) {
			t.Errorf("existing file modified: got %q, want %q", after, original)
		}
	})

	t.Run("concurrent init succeeds exactly once", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nested", "config.yaml")
		const callers = 16
		start := make(chan struct{})
		var succeeded atomic.Int32
		var existed atomic.Int32
		var otherErr atomic.Int32

		var wg sync.WaitGroup
		for range callers {
			wg.Go(func() {
				<-start
				err := InitFile(path)
				switch {
				case err == nil:
					succeeded.Add(1)
				case errors.Is(err, os.ErrExist):
					existed.Add(1)
				default:
					otherErr.Add(1)
					t.Errorf("unexpected concurrent InitFile error: %v", err)
				}
			})
		}

		close(start)
		wg.Wait()

		if got := succeeded.Load(); got != 1 {
			t.Errorf("succeeded = %d, want 1", got)
		}
		if got := existed.Load(); got != callers-1 {
			t.Errorf("os.ErrExist count = %d, want %d", got, callers-1)
		}
		if got := otherErr.Load(); got != 0 {
			t.Errorf("other errors = %d, want 0", got)
		}

		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		var doc map[string]any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("resulting file is not valid YAML: %v", err)
		}
	})
}

func TestParsePreservesExplicitIntervalForFlagOverride(t *testing.T) {
	cfg, err := Parse([]byte(validConfigYAML()+"interval: 0\n"), zerolog.Nop())
	if err != nil {
		t.Fatalf("Parse failed for interval: 0, want Load to allow fetch and CLI override: %v", err)
	}
	if cfg.Interval != 0 {
		t.Errorf("Interval = %d, want 0", cfg.Interval)
	}

	got, err := ResolveInterval(true, 30, cfg.Interval)
	if err != nil {
		t.Fatalf("ResolveInterval with CLI override: %v", err)
	}
	if got != 30*time.Minute {
		t.Errorf("ResolveInterval = %v, want 30m", got)
	}

	if _, err := ResolveInterval(false, DefaultInterval, cfg.Interval); err == nil {
		t.Fatal("ResolveInterval without CLI flag succeeded for config interval 0, want error")
	}
}

func TestParseResolvesEachContainerToOneTarget(t *testing.T) {
	yml := `
apiUser: user
apiKey: secret
qbittorrent:
  qbit-local:
    url: http://127.0.0.1:8080
    username: admin
    password: secret
    basicUser: proxy
    basicPass: proxy-secret
  " box ":
    url: http://127.0.0.1:8081
rtorrent:
  rt-local:
    url: http://127.0.0.1:8000/RPC2
    basicUser: rt-user
    basicPass: rt-secret
deluge:
  deluge-local:
    host: 127.0.0.1
    port: 58846
    username: daemon
    password: daemon-secret
  unused:
    host: 127.0.0.2
    port: 1
containers:
  films:
    size: 5T
    maxStalled: 4
    category: ptp
    client: qbit-local
  padded:
    size: 1T
    client: " box "
  shows:
    size: 2T
    client: rt-local
  music:
    size: 3T
    client: deluge-local
  dropbox:
    size: 4T
    watchDir: /tmp/watch
  both:
    size: 1T
    client: rt-local
    watchDir: /tmp/both
`
	cfg, err := Parse([]byte(yml), zerolog.Nop())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	want := map[string]Container{
		"films": {Size: "5T", MaxStalled: 4, Category: "ptp", Target: QBittorrentTarget{
			Name: "qbit-local", URL: "http://127.0.0.1:8080", Username: "admin", Password: "secret", BasicUser: "proxy", BasicPass: "proxy-secret",
		}},
		"padded": {Size: "1T", Target: QBittorrentTarget{Name: " box ", URL: "http://127.0.0.1:8081"}},
		"shows":  {Size: "2T", Target: RTorrentTarget{Name: "rt-local", URL: "http://127.0.0.1:8000/RPC2", BasicUser: "rt-user", BasicPass: "rt-secret"}},
		"music": {Size: "3T", Target: DelugeTarget{
			Name: "deluge-local", Host: "127.0.0.1", Port: 58846, Username: "daemon", Password: "daemon-secret",
		}},
		"dropbox": {Size: "4T", Target: WatchDirTarget{Path: "/tmp/watch"}},
		"both":    {Size: "1T", Target: WatchDirTarget{Path: "/tmp/both"}},
	}
	if !reflect.DeepEqual(cfg.Containers, want) {
		t.Errorf("Containers = %#v\nwant %#v", cfg.Containers, want)
	}
}

func TestParseFoldsAddPausedIntoStartPaused(t *testing.T) {
	for _, tt := range []struct {
		option string
		want   bool
	}{
		{option: "", want: false},
		{option: "startPaused: true", want: true},
		{option: "addPaused: true", want: true},
		{option: "startPaused: false\n    addPaused: true", want: true},
		{option: "startPaused: true\n    addPaused: false", want: true},
		{option: "startPaused: false\n    addPaused: false", want: false},
	} {
		t.Run(tt.option, func(t *testing.T) {
			cfg, err := Parse([]byte(validConfigYAML()+"    "+tt.option+"\n"), zerolog.Nop())
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got := cfg.Containers["main"].StartPaused; got != tt.want {
				t.Errorf("StartPaused = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseTrimsTagsAndDropsBlankOnes(t *testing.T) {
	for _, tt := range []struct {
		tags string
		want []string
	}{
		{tags: `[" archive ", "", "  ", ptp]`, want: []string{"archive", "ptp"}},
		{tags: `[" ", ""]`, want: nil},
		{tags: `[]`, want: nil},
	} {
		t.Run(tt.tags, func(t *testing.T) {
			cfg, err := Parse([]byte(validConfigYAML()+"    tags: "+tt.tags+"\n"), zerolog.Nop())
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got := cfg.Containers["main"].Tags; !slices.Equal(got, tt.want) {
				t.Errorf("Tags = %q, want %q", got, tt.want)
			}
		})
	}
}

func writeConfigFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(validConfigYAML()), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func TestFindPathLooksAtTheOverrideThenTheWorkingDirectoryThenTheDefaultPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(t.TempDir())
	defaultPath := filepath.Join(home, ".config", "ptparchiver-go", "config.yaml")

	if got, err := DefaultPath(); err != nil || got != defaultPath {
		t.Fatalf("DefaultPath = %q, %v; want %q", got, err, defaultPath)
	}

	_, err := FindPath("")
	if err == nil || !strings.Contains(err.Error(), filepath.Dir(defaultPath)) {
		t.Fatalf("FindPath error = %v, want one that names %s", err, filepath.Dir(defaultPath))
	}

	writeConfigFile(t, defaultPath)
	if got, err := FindPath(""); err != nil || got != defaultPath {
		t.Errorf("FindPath with a file at the default path = %q, %v; want %q", got, err, defaultPath)
	}

	writeConfigFile(t, "config.yaml")
	if got, err := FindPath(""); err != nil || got != "config.yaml" {
		t.Errorf("FindPath with a file in the working directory = %q, %v; want config.yaml", got, err)
	}

	override := filepath.Join(t.TempDir(), "missing.yaml")
	if got, err := FindPath(override); err != nil || got != override {
		t.Errorf("FindPath with an override = %q, %v; want %q", got, err, override)
	}
}

func TestParseWarnsWhenTagsCannotBeApplied(t *testing.T) {
	tests := []struct {
		name      string
		container string
		wantWarn  bool
	}{
		{name: "qbittorrent applies tags", container: "client: qbit-local\n    tags: [archive]", wantWarn: false},
		{name: "rtorrent ignores tags", container: "client: rt-local\n    tags: [archive]", wantWarn: true},
		{name: "deluge ignores tags", container: "client: deluge-local\n    tags: [archive]", wantWarn: true},
		{name: "watchDir ignores tags", container: "watchDir: /tmp/watch\n    tags: [archive]", wantWarn: true},
		{name: "blank tags are not tags", container: "client: rt-local\n    tags: [\" \"]", wantWarn: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			yml := `
apiUser: user
apiKey: secret
qbittorrent:
  qbit-local:
    url: http://127.0.0.1:8080
rtorrent:
  rt-local:
    url: http://127.0.0.1:8000/RPC2
deluge:
  deluge-local:
    host: 127.0.0.1
    port: 58846
containers:
  movies:
    size: 1T
    ` + tt.container + "\n"
			var logs bytes.Buffer
			if _, err := Parse([]byte(yml), zerolog.New(&logs)); err != nil {
				t.Fatalf("Parse: %v", err)
			}
			gotWarn := strings.Contains(logs.String(), "tags are only applied by qBittorrent")
			if gotWarn != tt.wantWarn {
				t.Errorf("tags warning logged = %v, want %v; logs: %s", gotWarn, tt.wantWarn, logs.String())
			}
		})
	}
}

func TestParseAcceptsADelugeClientWithTheRemovedBasicAuthKeys(t *testing.T) {
	yml := `
apiUser: user
apiKey: secret
deluge:
  d1:
    host: 127.0.0.1
    port: 58846
    basicUser: ""
    basicPass: old-value
containers:
  c1:
    size: 1T
    client: d1
`
	cfg, err := Parse([]byte(yml), zerolog.Nop())
	if err != nil {
		t.Fatalf("Parse of a config that still holds basicUser and basicPass under deluge: %v", err)
	}
	if got, want := cfg.Containers["c1"].Target, (DelugeTarget{Name: "d1", Host: "127.0.0.1", Port: 58846}); got != want {
		t.Errorf("Target = %#v, want %#v", got, want)
	}
}

func TestInitFileSampleOffersNoBasicAuthForDeluge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := InitFile(path); err != nil {
		t.Fatalf("InitFile: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	_, delugeNotes, found := strings.Cut(string(raw), "# For Deluge:")
	delugeNotes, _, _ = strings.Cut(delugeNotes, "# For watch directories:")
	if !found || strings.Contains(strings.ToLower(delugeNotes), "basic auth") {
		t.Errorf("the notes on Deluge in the sample are %q, want notes that offer no basic auth", delugeNotes)
	}

	var sample struct {
		Deluge map[string]map[string]any `yaml:"deluge"`
	}
	if err := yaml.Unmarshal(raw, &sample); err != nil {
		t.Fatalf("yaml.Unmarshal sample: %v", err)
	}
	if len(sample.Deluge) == 0 {
		t.Fatal("the sample holds no Deluge client")
	}
	for name, client := range sample.Deluge {
		for _, key := range []string{"basicUser", "basicPass"} {
			if _, ok := client[key]; ok {
				t.Errorf("Deluge client %s of the sample holds %s, which Deluge does not use", name, key)
			}
		}
	}
}
