package config

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"go.yaml.in/yaml/v3"
)

const (
	DefaultBaseURL  = "https://passthepopcorn.me"
	MinFetchSleep   = 5
	DefaultInterval = 360

	maxFetchSleepSeconds = math.MaxInt64 / int64(time.Second)
	maxIntervalMinutes   = math.MaxInt64 / int64(time.Minute)
)

type Config struct {
	ApiKey        string                  `yaml:"apiKey"`
	ApiUser       string                  `yaml:"apiUser"`
	BaseURL       string                  `yaml:"baseUrl"`
	QBitClients   map[string]QBitConfig   `yaml:"qbittorrent"`
	RTorrClients  map[string]RTorrConfig  `yaml:"rtorrent"`
	DelugeClients map[string]DelugeConfig `yaml:"deluge"`
	Containers    map[string]Container    `yaml:"containers"`
	FetchSleep    int                     `yaml:"fetchSleep"`
	Interval      int                     `yaml:"interval"`
}

type QBitConfig struct {
	URL       string `yaml:"url"`
	Username  string `yaml:"username"`
	Password  string `yaml:"password"`
	BasicUser string `yaml:"basicUser,omitempty"`
	BasicPass string `yaml:"basicPass,omitempty"`
}

type RTorrConfig struct {
	URL       string `yaml:"url"` // SCGI or HTTP(S) URL to rTorrent's XMLRPC endpoint
	BasicUser string `yaml:"basicUser,omitempty"`
	BasicPass string `yaml:"basicPass,omitempty"`
}

type DelugeConfig struct {
	Host      string `yaml:"host"`
	Port      int    `yaml:"port"`
	Username  string `yaml:"username"`
	Password  string `yaml:"password"`
	BasicUser string `yaml:"basicUser"`
	BasicPass string `yaml:"basicPass"`
}

type Container struct {
	// Size is the total storage allocation for this container
	// PTP will assign torrents until this total size is reached
	Size string `yaml:"size"`
	// MaxStalled sets the maximum number of partial/stalled torrents before pausing new downloads
	// Default is 0 (unlimited). Set a positive integer to limit stalled torrents
	MaxStalled int      `yaml:"maxStalled"`
	Category   string   `yaml:"category"`
	Tags       []string `yaml:"tags,omitempty"`
	Client     string   `yaml:"client,omitempty"`   // Name of the torrent client to use (optional)
	WatchDir   string   `yaml:"watchDir,omitempty"` // Directory to save .torrent files to (optional)
	// StartPaused determines if torrents should be added in a paused/stopped state
	StartPaused bool `yaml:"startPaused,omitempty"`
	// AddPaused is an alias for StartPaused for backward compatibility
	AddPaused bool `yaml:"addPaused,omitempty"`
}

func (c Container) UsesWatchDir() bool {
	return strings.TrimSpace(c.WatchDir) != ""
}

func (c Container) EffectiveClient() string {
	if c.UsesWatchDir() || strings.TrimSpace(c.Client) == "" {
		return ""
	}
	return c.Client
}

func Load(path string, logger zerolog.Logger) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	return Parse(data, logger)
}

func Parse(data []byte, logger zerolog.Logger) (*Config, error) {
	cfg := Config{
		FetchSleep: MinFetchSleep,
		Interval:   DefaultInterval,
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	if trimmed := strings.TrimSpace(cfg.BaseURL); trimmed == "" {
		cfg.BaseURL = DefaultBaseURL
	} else {
		cfg.BaseURL = strings.TrimRight(trimmed, "/")
	}

	if err := cfg.normalizeAndValidate(logger); err != nil {
		return nil, err
	}

	return &cfg, nil
}

func ResolveInterval(flagChanged bool, flagMinutes, configMinutes int) (time.Duration, error) {
	if flagChanged {
		return validateInterval(flagMinutes)
	}
	return validateInterval(configMinutes)
}

func validateInterval(minutes int) (time.Duration, error) {
	if minutes <= 0 {
		return 0, fmt.Errorf("interval must be positive (got %d minutes)", minutes)
	}
	if int64(minutes) > maxIntervalMinutes {
		return 0, fmt.Errorf("interval %d minutes overflows maximum duration", minutes)
	}
	return time.Duration(minutes) * time.Minute, nil
}

func recordClientNames[T any](clients map[string]T, kind string, seen map[string][]string, errs *[]error) {
	for _, name := range slices.Sorted(maps.Keys(clients)) {
		if strings.TrimSpace(name) == "" {
			*errs = append(*errs, fmt.Errorf("%s client name must not be empty", kind))
			continue
		}
		seen[name] = append(seen[name], kind)
	}
}

func (c *Config) normalizeAndValidate(logger zerolog.Logger) error {
	var errs []error

	if strings.TrimSpace(c.BaseURL) == "" {
		errs = append(errs, errors.New("baseUrl must not be empty"))
	}
	if strings.TrimSpace(c.ApiUser) == "" {
		errs = append(errs, errors.New("apiUser is required"))
	}
	if strings.TrimSpace(c.ApiKey) == "" {
		errs = append(errs, errors.New("apiKey is required"))
	}

	if c.FetchSleep < 0 {
		errs = append(errs, fmt.Errorf("fetchSleep must not be negative (got %d)", c.FetchSleep))
	} else if int64(c.FetchSleep) > maxFetchSleepSeconds {
		errs = append(errs, fmt.Errorf("fetchSleep %d seconds overflows duration", c.FetchSleep))
	} else if c.FetchSleep < MinFetchSleep {
		logger.Warn().
			Int("configured", c.FetchSleep).
			Int("effective", MinFetchSleep).
			Msg("fetchSleep is below minimum; clamping to prevent rate-limit bans")
		c.FetchSleep = MinFetchSleep
	}

	clientTypes := make(map[string][]string)
	recordClientNames(c.QBitClients, "qbittorrent", clientTypes, &errs)
	recordClientNames(c.RTorrClients, "rtorrent", clientTypes, &errs)
	recordClientNames(c.DelugeClients, "deluge", clientTypes, &errs)

	for _, name := range slices.Sorted(maps.Keys(c.DelugeClients)) {
		dc := c.DelugeClients[name]
		if dc.Port <= 0 || dc.Port > 65535 {
			errs = append(errs, fmt.Errorf("deluge client %q has invalid port %d (must be 1-65535)", name, dc.Port))
		}
	}

	for _, name := range slices.Sorted(maps.Keys(clientTypes)) {
		if types := clientTypes[name]; len(types) > 1 {
			errs = append(errs, fmt.Errorf("client name %q is defined under multiple client types (%s)", name, strings.Join(types, ", ")))
		}
	}

	if len(c.Containers) == 0 {
		errs = append(errs, errors.New("at least one container must be configured"))
	}

	for _, name := range slices.Sorted(maps.Keys(c.Containers)) {
		container := c.Containers[name]
		hasClient := strings.TrimSpace(container.Client) != ""
		hasWatchDir := container.UsesWatchDir()

		if !hasClient && !hasWatchDir {
			errs = append(errs, fmt.Errorf("container %q must specify either client or watchDir", name))
			continue
		}
		if hasClient {
			if _, ok := clientTypes[container.Client]; !ok {
				errs = append(errs, fmt.Errorf("container %q references unknown client %q", name, container.Client))
			}
		}
		if hasClient && hasWatchDir {
			logger.Warn().
				Str("container", name).
				Str("client", container.Client).
				Str("watchDir", container.WatchDir).
				Msg("container specifies both client and watchDir; using watchDir and ignoring client")
		}
		hasTags := slices.ContainsFunc(container.Tags, func(tag string) bool { return strings.TrimSpace(tag) != "" })
		if hasTags && (hasWatchDir || !slices.Equal(clientTypes[container.Client], []string{"qbittorrent"})) {
			logger.Warn().
				Str("container", name).
				Strs("tags", container.Tags).
				Msg("tags are only applied by qBittorrent; ignoring them for this container")
		}
	}

	return errors.Join(errs...)
}
