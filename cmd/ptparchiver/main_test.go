package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"

	"github.com/s0up4200/ptparchiver-go/internal/config"
)

func withCLIState(t *testing.T, configPath string) {
	t.Helper()
	oldCfgFile := cfgFile
	oldInterval := interval
	cfgFile = configPath
	interval = config.DefaultInterval
	t.Cleanup(func() {
		cfgFile = oldCfgFile
		interval = oldInterval
	})
}

func TestRunInitCreatesSecureDefaultAndNestedCustomConfigs(t *testing.T) {
	t.Run("default path in home directory", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		withCLIState(t, "")

		if err := runInit(&cobra.Command{}, nil); err != nil {
			t.Fatalf("runInit: %v", err)
		}

		wantPath := filepath.Join(home, ".config", "ptparchiver-go", "config.yaml")
		if runtime.GOOS != "windows" {
			dirInfo, err := os.Stat(filepath.Dir(wantPath))
			if err != nil {
				t.Fatalf("Stat dir: %v", err)
			}
			if got := dirInfo.Mode().Perm(); got != 0o700 {
				t.Errorf("dir perm = %04o, want 0700", got)
			}

			fileInfo, err := os.Stat(wantPath)
			if err != nil {
				t.Fatalf("Stat file: %v", err)
			}
			if got := fileInfo.Mode().Perm(); got != 0o600 {
				t.Errorf("file perm = %04o, want 0600", got)
			}
		}

		if err := runInit(&cobra.Command{}, nil); !errors.Is(err, os.ErrExist) {
			t.Fatalf("second runInit error = %v, want os.ErrExist", err)
		}
	})

	t.Run("nested custom config path", func(t *testing.T) {
		base := t.TempDir()
		customPath := filepath.Join(base, "nested", "dir", "custom.yaml")
		withCLIState(t, customPath)

		if err := runInit(&cobra.Command{}, nil); err != nil {
			t.Fatalf("runInit: %v", err)
		}

		if runtime.GOOS != "windows" {
			for _, dir := range []string{filepath.Join(base, "nested"), filepath.Dir(customPath)} {
				dirInfo, err := os.Stat(dir)
				if err != nil {
					t.Fatalf("Stat(%s): %v", dir, err)
				}
				if got := dirInfo.Mode().Perm(); got != 0o700 {
					t.Errorf("dir %s perm = %04o, want 0700", dir, got)
				}
			}

			fileInfo, err := os.Stat(customPath)
			if err != nil {
				t.Fatalf("Stat file: %v", err)
			}
			if got := fileInfo.Mode().Perm(); got != 0o600 {
				t.Errorf("file perm = %04o, want 0600", got)
			}
		}
	})
}

func TestRunServiceRejectsInvalidIntervalsBeforeConnectingToClients(t *testing.T) {
	var clientHits atomic.Int32
	clientSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clientHits.Add(1)
		http.Error(w, "client should not be contacted", http.StatusInternalServerError)
	}))
	t.Cleanup(clientSrv.Close)

	writeConfig := func(t *testing.T, extra string) string {
		t.Helper()
		content := fmt.Sprintf(`
apiUser: user
apiKey: key
baseUrl: http://127.0.0.1:1
qbittorrent:
  qbit-local:
    url: %s
    username: admin
    password: secret
containers:
  main:
    size: 1T
    client: qbit-local
%s`, clientSrv.URL, extra)
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		return path
	}

	cases := []struct {
		name        string
		configExtra string
		flagArgs    []string
	}{
		{name: "CLI interval zero", flagArgs: []string{"--interval", "0"}},
		{name: "CLI interval negative", flagArgs: []string{"--interval", "-5"}},
		{name: "CLI interval overflow", flagArgs: []string{"--interval", "153722868"}},
		{name: "config interval zero", configExtra: "interval: 0\n"},
		{name: "config interval negative", configExtra: "interval: -5\n"},
		{name: "config interval overflow", configExtra: "interval: 153722868\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clientHits.Store(0)
			withCLIState(t, writeConfig(t, tc.configExtra))

			cmd := &cobra.Command{}
			cmd.Flags().IntVar(&interval, "interval", config.DefaultInterval, "fetch interval in minutes")
			if err := cmd.ParseFlags(tc.flagArgs); err != nil {
				t.Fatalf("ParseFlags: %v", err)
			}

			err := runService(cmd, nil)
			if err == nil {
				t.Fatal("runService succeeded, want error")
			}
			if !strings.Contains(err.Error(), "interval") {
				t.Errorf("error = %q, want mention of interval", err)
			}
			if got := clientHits.Load(); got != 0 {
				t.Errorf("torrent client received %d requests before interval check, want 0", got)
			}
		})
	}
}

func TestRunFetchFailsFastOnInvalidConfigBeforeConnecting(t *testing.T) {
	var clientHits atomic.Int32
	clientSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clientHits.Add(1)
		http.Error(w, "client should not be contacted", http.StatusInternalServerError)
	}))
	t.Cleanup(clientSrv.Close)

	content := fmt.Sprintf(`
apiUser: user
qbittorrent:
  qbit-local:
    url: %s
    username: admin
    password: secret
containers:
  main:
    size: 1T
    client: qbit-local
`, clientSrv.URL)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	withCLIState(t, path)

	err := runFetch(&cobra.Command{}, nil)
	if err == nil {
		t.Fatal("runFetch succeeded with missing apiKey, want error")
	}
	if !strings.Contains(err.Error(), "apiKey") {
		t.Errorf("error = %q, want mention of apiKey", err)
	}
	if got := clientHits.Load(); got != 0 {
		t.Errorf("torrent client received %d requests before config validation, want 0", got)
	}
}

func TestRunServiceAllowsCLIIntervalOverrideWhenConfigIntervalIsZero(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var clientHits atomic.Int32
	clientSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clientHits.Add(1)
		cancel()
		http.Error(w, "stop after the first cycle reaches the client", http.StatusInternalServerError)
	}))
	t.Cleanup(clientSrv.Close)

	content := fmt.Sprintf(`
apiUser: user
apiKey: key
baseUrl: http://127.0.0.1:1
interval: 0
qbittorrent:
  qbit-local:
    url: %s
    username: admin
    password: secret
containers:
  main:
    size: 1T
    client: qbit-local
`, clientSrv.URL)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	withCLIState(t, path)

	cmd := &cobra.Command{}
	cmd.SetContext(ctx)
	cmd.Flags().IntVar(&interval, "interval", config.DefaultInterval, "fetch interval in minutes")
	if err := cmd.ParseFlags([]string{"--interval", "30"}); err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}

	if err := runService(cmd, nil); err != nil {
		t.Fatalf("runService error = %v, want a clean stop after CLI --interval 30 overrides config interval: 0", err)
	}
	if got := clientHits.Load(); got == 0 {
		t.Errorf("expected runService to reach the client in its first cycle after a valid CLI override")
	}
}

func TestAFailedCommandPrintsNoUsage(t *testing.T) {
	withCLIState(t, "")
	var output bytes.Buffer
	rootCmd.SetOut(&output)
	rootCmd.SetErr(&output)
	rootCmd.SetArgs([]string{"fetch", "--config", filepath.Join(t.TempDir(), "missing.yaml")})
	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
	})

	if err := rootCmd.Execute(); err == nil {
		t.Fatal("fetch with a missing config succeeded, want an error")
	}
	if strings.Contains(output.String(), "Usage:") {
		t.Errorf("a failed fetch printed the usage text:\n%s", output.String())
	}
}
