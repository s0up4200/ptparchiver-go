package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
		if cfg.BaseURL != DefaultBaseURL {
			t.Errorf("BaseURL = %q, want %q", cfg.BaseURL, DefaultBaseURL)
		}
		if cfg.FetchSleep != MinFetchSleep {
			t.Errorf("FetchSleep = %d, want %d", cfg.FetchSleep, MinFetchSleep)
		}
		if cfg.Interval != DefaultInterval {
			t.Errorf("Interval = %d, want %d", cfg.Interval, DefaultInterval)
		}
		if logs.Len() != 0 {
			t.Errorf("unexpected warnings for omitted defaults: %s", logs.String())
		}
	})

	t.Run("trims trailing slashes from baseUrl", func(t *testing.T) {
		yml := validConfigYAML() + "baseUrl: https://example.test/ptp///\n"
		cfg, err := Parse([]byte(yml), zerolog.Nop())
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if cfg.BaseURL != "https://example.test/ptp" {
			t.Errorf("BaseURL = %q, want %q", cfg.BaseURL, "https://example.test/ptp")
		}
	})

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
			if cfg.FetchSleep != MinFetchSleep {
				t.Errorf("FetchSleep = %d, want %d", cfg.FetchSleep, MinFetchSleep)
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
		if cfg.FetchSleep != 12 {
			t.Errorf("FetchSleep = %d, want 12", cfg.FetchSleep)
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
	if cfg.Containers["both"].WatchDir != "/tmp/watch" {
		t.Errorf("WatchDir = %q, want /tmp/watch", cfg.Containers["both"].WatchDir)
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
	if cfg.BaseURL != DefaultBaseURL {
		t.Errorf("BaseURL = %q, want %q", cfg.BaseURL, DefaultBaseURL)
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

	var sample Config
	if err := yaml.Unmarshal(raw, &sample); err != nil {
		t.Fatalf("yaml.Unmarshal sample: %v", err)
	}
	if got := sample.Containers["rtorrent-container"].Client; got != "rtorrent-remote" {
		t.Errorf("rtorrent-container client = %q, want rtorrent-remote", got)
	}

	withCreds := strings.Replace(string(raw), `apiKey: ""`, `apiKey: test-key`, 1)
	withCreds = strings.Replace(withCreds, `apiUser: ""`, `apiUser: test-user`, 1)
	var logs bytes.Buffer
	if _, err := Parse([]byte(withCreds), zerolog.New(&logs)); err != nil {
		t.Fatalf("Parse sample with credentials: %v", err)
	}
	if logs.Len() != 0 {
		t.Errorf("unexpected warnings for sample config: %s", logs.String())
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
		var cfg Config
		if err := yaml.Unmarshal(raw, &cfg); err != nil {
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

func TestEffectiveClientPreservesRawNameWhenNonBlank(t *testing.T) {
	yml := `
apiUser: user
apiKey: secret
qbittorrent:
  " box ":
    url: http://127.0.0.1:8080
containers:
  padded:
    size: 1T
    client: " box "
`
	cfg, err := Parse([]byte(yml), zerolog.Nop())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := cfg.Containers["padded"].EffectiveClient(); got != " box " {
		t.Errorf("EffectiveClient() = %q, want %q", got, " box ")
	}

	blank := Container{Client: "   "}
	if got := blank.EffectiveClient(); got != "" {
		t.Errorf("blank EffectiveClient() = %q, want empty string", got)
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
	if got := cfg.DelugeClients["d1"].Host; got != "127.0.0.1" {
		t.Errorf("deluge host = %q, want 127.0.0.1", got)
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
