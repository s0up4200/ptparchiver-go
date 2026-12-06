package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

const sampleConfigHeader = `# PTP Archiver Configuration
#
# Fill in your PTP API credentials and configure your torrent clients.
# You can use qBittorrent, rTorrent, Deluge, or a watch directory for your containers.
#
# For qBittorrent:
# - URL format: http(s)://hostname:port
# - Optional HTTP basic auth credentials
#
# For rTorrent/ruTorrent:
# - URL format: http(s)://hostname/rutorrent/plugins/httprpc/action.php
# - Optional HTTP basic auth credentials
#
# For Deluge:
# - Host: hostname or IP address of the Deluge daemon
# - Port: Deluge daemon port (default: 58846)
# - Username and Password for the Deluge daemon
# - Optional HTTP basic auth credentials
#
# For watch directories:
# - Just specify the path where .torrent files should be saved
#
# Read the full guide at /wiki.php?action=article&id=310

`

func sampleConfig() Config {
	return Config{
		ApiKey:  "",
		ApiUser: "",
		BaseURL: DefaultBaseURL,
		QBitClients: map[string]QBitConfig{
			"qbit-local": {
				URL:       "http://localhost:8080",
				Username:  "admin",
				Password:  "adminadmin",
				BasicUser: "",
				BasicPass: "",
			},
		},
		RTorrClients: map[string]RTorrConfig{
			"rtorrent-remote": {
				URL:       "http://mydomain.com/rutorrent/plugins/httprpc/action.php",
				BasicUser: "",
				BasicPass: "",
			},
		},
		DelugeClients: map[string]DelugeConfig{
			"deluge-local": {
				Host:      "localhost",
				Port:      58846,
				Username:  "admin",
				Password:  "adminadmin",
				BasicUser: "",
				BasicPass: "",
			},
		},
		Containers: map[string]Container{
			"qbit-container": {
				Size:       "5T",
				MaxStalled: 5,
				Category:   "ptp-archive",
				Tags:       []string{"ptp", "archive"},
				Client:     "qbit-local",
			},
			"rtorrent-container": {
				Size:       "5T",
				MaxStalled: 5,
				Category:   "ptp-archive",
				Client:     "rtorrent-remote",
			},
			"deluge-container": {
				Size:        "5T",
				Category:    "ptp-archive",
				Client:      "deluge-local",
				StartPaused: false,
			},
			"watch-container": {
				Size:     "5T",
				WatchDir: "/path/to/watch/directory",
			},
		},
		FetchSleep: MinFetchSleep,
		Interval:   DefaultInterval,
	}
}

func InitFile(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("config file path must not be empty")
	}

	data, err := yaml.Marshal(sampleConfig())
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("could not create config directory: %w", err)
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("config file already exists at %s: %w", path, err)
		}
		return fmt.Errorf("failed to create config file: %w", err)
	}

	content := append([]byte(sampleConfigHeader), data...)
	if _, err := f.Write(content); err != nil {
		return errors.Join(
			fmt.Errorf("failed to write config file: %w", err),
			f.Close(),
			os.Remove(path),
		)
	}
	if err := f.Sync(); err != nil {
		return errors.Join(
			fmt.Errorf("failed to sync config file: %w", err),
			f.Close(),
			os.Remove(path),
		)
	}
	if err := f.Close(); err != nil {
		return errors.Join(
			fmt.Errorf("failed to close config file: %w", err),
			os.Remove(path),
		)
	}

	return nil
}
