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
#
# For watch directories:
# - Just specify the path where .torrent files should be saved
#
# Read the full guide at /wiki.php?action=article&id=310

`

func sampleConfig() rawConfig {
	return rawConfig{
		ApiKey:  "",
		ApiUser: "",
		BaseURL: DefaultBaseURL,
		QBitClients: map[string]rawQBittorrent{
			"qbit-local": {
				URL:       "http://localhost:8080",
				Username:  "admin",
				Password:  "adminadmin",
				BasicUser: "",
				BasicPass: "",
			},
		},
		RTorrClients: map[string]rawRTorrent{
			"rtorrent-remote": {
				URL:       "http://mydomain.com/rutorrent/plugins/httprpc/action.php",
				BasicUser: "",
				BasicPass: "",
			},
		},
		DelugeClients: map[string]rawDeluge{
			"deluge-local": {
				Host:     "localhost",
				Port:     58846,
				Username: "admin",
				Password: "adminadmin",
			},
		},
		Containers: map[string]rawContainer{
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

func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "ptparchiver-go", "config.yaml"), nil
}

func FindPath(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	if _, err := os.Stat("config.yaml"); err == nil {
		return "config.yaml", nil
	}
	defaultPath, err := DefaultPath()
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(defaultPath); err == nil {
		return defaultPath, nil
	}
	return "", fmt.Errorf("no config file found in current directory or %s", filepath.Dir(defaultPath))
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
