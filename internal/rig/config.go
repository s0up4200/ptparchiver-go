package rig

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	APIUser = "rig-user"
	APIKey  = "rig-key"
)

type Config struct {
	yaml []byte
}

type guardedConfig struct {
	APIKey      string                      `yaml:"apiKey"`
	APIUser     string                      `yaml:"apiUser"`
	BaseURL     string                      `yaml:"baseUrl"`
	QBittorrent map[string]guardedURLClient `yaml:"qbittorrent"`
	RTorrent    map[string]guardedRTorrent  `yaml:"rtorrent"`
	Deluge      map[string]guardedDeluge    `yaml:"deluge"`
	Containers  map[string]guardedContainer `yaml:"containers"`
	FetchSleep  any                         `yaml:"fetchSleep"`
	Interval    any                         `yaml:"interval"`
}

type guardedURLClient struct {
	URL       string `yaml:"url"`
	Username  any    `yaml:"username"`
	Password  any    `yaml:"password"`
	BasicUser any    `yaml:"basicUser"`
	BasicPass any    `yaml:"basicPass"`
}

type guardedRTorrent struct {
	URL       string `yaml:"url"`
	BasicUser any    `yaml:"basicUser"`
	BasicPass any    `yaml:"basicPass"`
}

type guardedDeluge struct {
	Host      string `yaml:"host"`
	Port      any    `yaml:"port"`
	Username  any    `yaml:"username"`
	Password  any    `yaml:"password"`
	BasicUser any    `yaml:"basicUser"`
	BasicPass any    `yaml:"basicPass"`
}

type guardedContainer struct {
	Size        any    `yaml:"size"`
	MaxStalled  any    `yaml:"maxStalled"`
	Category    any    `yaml:"category"`
	Tags        any    `yaml:"tags"`
	Client      any    `yaml:"client"`
	WatchDir    string `yaml:"watchDir"`
	StartPaused any    `yaml:"startPaused"`
	AddPaused   any    `yaml:"addPaused"`
}

func CheckConfig(text string) (Config, error) {
	var cfg guardedConfig
	dec := yaml.NewDecoder(strings.NewReader(text))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("rig refuses config: %w", err)
	}

	var errs []error
	if cfg.APIUser != APIUser {
		errs = append(errs, fmt.Errorf("apiUser must be the rig value %q", APIUser))
	}
	if cfg.APIKey != APIKey {
		errs = append(errs, fmt.Errorf("apiKey must be the rig value %q", APIKey))
	}
	if err := checkLoopbackURL(cfg.BaseURL, "http", "https"); err != nil {
		errs = append(errs, fmt.Errorf("baseUrl: %w", err))
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.QBittorrent)) {
		if err := checkLoopbackURL(cfg.QBittorrent[name].URL, "http", "https"); err != nil {
			errs = append(errs, fmt.Errorf("qbittorrent %q url: %w", name, err))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.RTorrent)) {
		if err := checkLoopbackURL(cfg.RTorrent[name].URL, "http", "https", "scgi"); err != nil {
			errs = append(errs, fmt.Errorf("rtorrent %q url: %w", name, err))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Deluge)) {
		if !isLoopbackLiteral(cfg.Deluge[name].Host) {
			errs = append(errs, fmt.Errorf("deluge %q host: %q is not a loopback IP literal", name, cfg.Deluge[name].Host))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Containers)) {
		if isNetworkPath(cfg.Containers[name].WatchDir) {
			errs = append(errs, fmt.Errorf("container %q watchDir: %q names a network host", name, cfg.Containers[name].WatchDir))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return Config{}, fmt.Errorf("rig refuses config: %w", err)
	}

	return Config{yaml: bytes.Clone([]byte(text))}, nil
}

func QuoteYAML(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func isNetworkPath(path string) bool {
	path = strings.TrimSpace(path)
	return len(path) >= 2 && strings.ContainsRune(`\/`, rune(path[0])) && strings.ContainsRune(`\/`, rune(path[1]))
}

func checkLoopbackURL(raw string, schemes ...string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	if !slices.Contains(schemes, strings.ToLower(parsed.Scheme)) {
		return fmt.Errorf("%q must use one of the schemes %s", raw, strings.Join(schemes, ", "))
	}
	if !isLoopbackLiteral(parsed.Hostname()) {
		return fmt.Errorf("host of %q is not a loopback IP literal", raw)
	}
	return nil
}

func isLoopbackLiteral(host string) bool {
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Zone() == "" && addr.IsLoopback()
}
