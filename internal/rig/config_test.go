package rig_test

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

const acceptedConfig = `
apiUser: rig-user
apiKey: rig-key
baseUrl: http://127.0.0.1:8081
fetchSleep: 0
interval: 360
qbittorrent:
  qbit:
    url: http://127.0.0.1:8080
    username: admin
    password: adminadmin
    basicUser: ""
    basicPass: ""
rtorrent:
  rtorrent:
    url: http://[::1]:8000/RPC2
    basicUser: ""
    basicPass: ""
deluge:
  deluge:
    host: 127.0.0.1
    port: 58846
    username: rig
    password: rig
containers:
  films:
    size: 5T
    maxStalled: 2
    category: archive
    tags: [ptp]
    client: qbit
    startPaused: true
  watched:
    size: 5T
    watchDir: /tmp/watch
    addPaused: false
`

func TestCheckConfigAcceptsLoopbackConfigWithEveryKnownKey(t *testing.T) {
	if _, err := rig.CheckConfig(acceptedConfig); err != nil {
		t.Fatalf("CheckConfig: %v", err)
	}
}

func TestCheckConfigRefusals(t *testing.T) {
	tests := []struct {
		name    string
		old     string
		new     string
		mention string
	}{
		{"missing baseUrl", "baseUrl: http://127.0.0.1:8081\n", "", "baseUrl"},
		{"real PTP URL", "http://127.0.0.1:8081", "https://passthepopcorn.me", "baseUrl"},
		{"localhost as baseUrl", "http://127.0.0.1:8081", "http://localhost:8081", "baseUrl"},
		{"loopback only in user info of baseUrl", "http://127.0.0.1:8081", "http://127.0.0.1@example.invalid", "baseUrl"},
		{"non-http baseUrl", "http://127.0.0.1:8081", "ftp://127.0.0.1:8081", "baseUrl"},
		{"non-loopback qBittorrent URL", "http://127.0.0.1:8080", "http://192.0.2.10:8080", "qbittorrent"},
		{"localhost as qBittorrent URL", "http://127.0.0.1:8080", "http://localhost:8080", "qbittorrent"},
		{"non-loopback rTorrent URL", "http://[::1]:8000/RPC2", "http://rtorrent.example.invalid/RPC2", "rtorrent"},
		{"non-loopback Deluge host", "host: 127.0.0.1", "host: 192.0.2.10", "deluge"},
		{"localhost as Deluge host", "host: 127.0.0.1", "host: localhost", "deluge"},
		{"other API user", "apiUser: rig-user", "apiUser: someone", "apiUser"},
		{"other API key", "apiKey: rig-key", "apiKey: secret", "apiKey"},
		{"watch directory on a network host", "watchDir: /tmp/watch", `watchDir: '\\192.0.2.10\share\watch'`, "watchDir"},
		{"watch directory on a network host with slashes", "watchDir: /tmp/watch", "watchDir: //192.0.2.10/share/watch", "watchDir"},
		{"unknown top-level key", "fetchSleep: 0", "fetchSleep: 0\nproxyUrl: http://192.0.2.10", "proxyUrl"},
		{"unknown client field", "port: 58846", "port: 58846\n    fallbackHost: 192.0.2.10", "fallbackHost"},
		{"unknown container field", "size: 5T\n    maxStalled", "size: 5T\n    mirror: http://192.0.2.10\n    maxStalled", "mirror"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(acceptedConfig, tt.old) {
				t.Fatalf("accepted config does not hold %q", tt.old)
			}
			_, err := rig.CheckConfig(strings.Replace(acceptedConfig, tt.old, tt.new, 1))
			if err == nil {
				t.Fatal("CheckConfig accepted the config")
			}
			if !strings.Contains(err.Error(), tt.mention) {
				t.Errorf("error %q does not name %q", err, tt.mention)
			}
		})
	}
}

func TestQuoteYAMLKeepsAPathWithAnApostrophe(t *testing.T) {
	path := `C:\Users\O'Brien\Temp\watch`
	text := strings.Replace(acceptedConfig, "watchDir: /tmp/watch", "watchDir: "+rig.QuoteYAML(path), 1)
	if _, err := rig.CheckConfig(text); err != nil {
		t.Fatalf("CheckConfig: %v", err)
	}

	var decoded struct {
		Containers map[string]struct {
			WatchDir string `yaml:"watchDir"`
		} `yaml:"containers"`
	}
	if err := yaml.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if got := decoded.Containers["watched"].WatchDir; got != path {
		t.Errorf("watchDir = %q, want %q", got, path)
	}
}
