package config

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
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
	ApiKey     string
	ApiUser    string
	BaseURL    *url.URL
	Containers map[string]Container
	FetchSleep time.Duration
	Interval   int
}

type Container struct {
	Size        string
	MaxStalled  int
	Category    string
	Tags        []string
	StartPaused bool
	Target      Target
}

type Target interface {
	containerTarget()
}

type WatchDirTarget struct {
	Path string
}

type QBittorrentTarget struct {
	Name      string
	URL       string
	Username  string
	Password  string
	BasicUser string
	BasicPass string
}

type RTorrentTarget struct {
	Name      string
	URL       string
	BasicUser string
	BasicPass string
}

type DelugeTarget struct {
	Name     string
	Host     string
	Port     int
	Username string
	Password string
}

func (WatchDirTarget) containerTarget()    {}
func (QBittorrentTarget) containerTarget() {}
func (RTorrentTarget) containerTarget()    {}
func (DelugeTarget) containerTarget()      {}

type rawConfig struct {
	ApiKey        string                    `yaml:"apiKey"`
	ApiUser       string                    `yaml:"apiUser"`
	BaseURL       string                    `yaml:"baseUrl"`
	QBitClients   map[string]rawQBittorrent `yaml:"qbittorrent"`
	RTorrClients  map[string]rawRTorrent    `yaml:"rtorrent"`
	DelugeClients map[string]rawDeluge      `yaml:"deluge"`
	Containers    map[string]rawContainer   `yaml:"containers"`
	FetchSleep    int                       `yaml:"fetchSleep"`
	Interval      int                       `yaml:"interval"`
}

type rawQBittorrent struct {
	URL       string `yaml:"url"`
	Username  string `yaml:"username"`
	Password  string `yaml:"password"`
	BasicUser string `yaml:"basicUser,omitempty"`
	BasicPass string `yaml:"basicPass,omitempty"`
}

type rawRTorrent struct {
	URL       string `yaml:"url"`
	BasicUser string `yaml:"basicUser,omitempty"`
	BasicPass string `yaml:"basicPass,omitempty"`
}

type rawDeluge struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

type rawContainer struct {
	Size        string   `yaml:"size"`
	MaxStalled  int      `yaml:"maxStalled"`
	Category    string   `yaml:"category"`
	Tags        []string `yaml:"tags,omitempty"`
	Client      string   `yaml:"client,omitempty"`
	WatchDir    string   `yaml:"watchDir,omitempty"`
	StartPaused bool     `yaml:"startPaused,omitempty"`
	AddPaused   bool     `yaml:"addPaused,omitempty"`
}

func Load(path string, logger zerolog.Logger) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	return Parse(data, logger)
}

func Parse(data []byte, logger zerolog.Logger) (*Config, error) {
	raw := rawConfig{
		FetchSleep: MinFetchSleep,
		Interval:   DefaultInterval,
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	return raw.resolve(logger)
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

func parseBaseURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		trimmed = DefaultBaseURL
	}
	trimmed = strings.TrimRight(trimmed, "/")
	if trimmed == "" {
		return nil, errors.New("baseUrl must not be empty")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("baseUrl is not a valid URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("baseUrl %q must be an http or https URL with a host", raw)
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed, nil
}

func cleanTags(tags []string) []string {
	var kept []string
	for _, tag := range tags {
		if trimmed := strings.TrimSpace(tag); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return kept
}

func (raw rawConfig) clientTarget(name string) Target {
	if qb, ok := raw.QBitClients[name]; ok {
		return QBittorrentTarget{Name: name, URL: qb.URL, Username: qb.Username, Password: qb.Password, BasicUser: qb.BasicUser, BasicPass: qb.BasicPass}
	}
	if rt, ok := raw.RTorrClients[name]; ok {
		return RTorrentTarget{Name: name, URL: rt.URL, BasicUser: rt.BasicUser, BasicPass: rt.BasicPass}
	}
	if dl, ok := raw.DelugeClients[name]; ok {
		return DelugeTarget{Name: name, Host: dl.Host, Port: dl.Port, Username: dl.Username, Password: dl.Password}
	}
	return nil
}

func (raw rawConfig) resolve(logger zerolog.Logger) (*Config, error) {
	var errs []error
	cfg := &Config{
		ApiKey:     raw.ApiKey,
		ApiUser:    raw.ApiUser,
		Containers: make(map[string]Container, len(raw.Containers)),
		FetchSleep: MinFetchSleep * time.Second,
		Interval:   raw.Interval,
	}

	baseURL, err := parseBaseURL(raw.BaseURL)
	if err != nil {
		errs = append(errs, err)
	}
	cfg.BaseURL = baseURL

	if strings.TrimSpace(raw.ApiUser) == "" {
		errs = append(errs, errors.New("apiUser is required"))
	}
	if strings.TrimSpace(raw.ApiKey) == "" {
		errs = append(errs, errors.New("apiKey is required"))
	}

	if raw.FetchSleep < 0 {
		errs = append(errs, fmt.Errorf("fetchSleep must not be negative (got %d)", raw.FetchSleep))
	} else if int64(raw.FetchSleep) > maxFetchSleepSeconds {
		errs = append(errs, fmt.Errorf("fetchSleep %d seconds overflows duration", raw.FetchSleep))
	} else if raw.FetchSleep < MinFetchSleep {
		logger.Warn().
			Int("configured", raw.FetchSleep).
			Int("effective", MinFetchSleep).
			Msg("fetchSleep is below minimum; clamping to prevent rate-limit bans")
	} else {
		cfg.FetchSleep = time.Duration(raw.FetchSleep) * time.Second
	}

	clientTypes := make(map[string][]string)
	recordClientNames(raw.QBitClients, "qbittorrent", clientTypes, &errs)
	recordClientNames(raw.RTorrClients, "rtorrent", clientTypes, &errs)
	recordClientNames(raw.DelugeClients, "deluge", clientTypes, &errs)

	for _, name := range slices.Sorted(maps.Keys(raw.DelugeClients)) {
		dc := raw.DelugeClients[name]
		if dc.Port <= 0 || dc.Port > 65535 {
			errs = append(errs, fmt.Errorf("deluge client %q has invalid port %d (must be 1-65535)", name, dc.Port))
		}
	}

	for _, name := range slices.Sorted(maps.Keys(clientTypes)) {
		if types := clientTypes[name]; len(types) > 1 {
			errs = append(errs, fmt.Errorf("client name %q is defined under multiple client types (%s)", name, strings.Join(types, ", ")))
		}
	}

	if len(raw.Containers) == 0 {
		errs = append(errs, errors.New("at least one container must be configured"))
	}

	for _, name := range slices.Sorted(maps.Keys(raw.Containers)) {
		container := raw.Containers[name]
		hasClient := strings.TrimSpace(container.Client) != ""
		hasWatchDir := strings.TrimSpace(container.WatchDir) != ""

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

		var target Target = WatchDirTarget{Path: container.WatchDir}
		if !hasWatchDir {
			target = raw.clientTarget(container.Client)
		}
		tags := cleanTags(container.Tags)
		if _, appliesTags := target.(QBittorrentTarget); len(tags) > 0 && !appliesTags {
			logger.Warn().
				Str("container", name).
				Strs("tags", tags).
				Msg("tags are only applied by qBittorrent; ignoring them for this container")
		}

		cfg.Containers[name] = Container{
			Size:        container.Size,
			MaxStalled:  container.MaxStalled,
			Category:    container.Category,
			Tags:        tags,
			StartPaused: container.StartPaused || container.AddPaused,
			Target:      target,
		}
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return cfg, nil
}
