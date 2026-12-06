package version

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/rs/zerolog/log"
)

var (
	Version string
	Commit  string
	Date    string
	BuiltBy string
)

const (
	GitHubAPIURL   = "https://api.github.com"
	defaultTimeout = 10 * time.Second
)

type UpdateStatus int

const (
	_ UpdateStatus = iota
	UpToDate
	UpdateAvailable
	DevBuild
)

type metadata struct {
	Version string
	Commit  string
	Date    string
	BuiltBy string
}

func Initialize() {
	info, _ := debug.ReadBuildInfo()
	resolved := resolveBuildInfo(metadata{Version: Version, Commit: Commit, Date: Date, BuiltBy: BuiltBy}, info)
	Version, Commit, Date, BuiltBy = resolved.Version, resolved.Commit, resolved.Date, resolved.BuiltBy
}

func resolveBuildInfo(injected metadata, info *debug.BuildInfo) metadata {
	var mainVersion string
	settings := map[string]string{}
	if info != nil {
		mainVersion = info.Main.Version
		for _, s := range info.Settings {
			settings[s.Key] = s.Value
		}
	}
	if mainVersion == "(devel)" {
		mainVersion = ""
	}

	revision := settings["vcs.revision"]
	revision = revision[:min(len(revision), 7)]

	return metadata{
		Version: cmp.Or(injected.Version, mainVersion, "dev"),
		Commit:  cmp.Or(injected.Commit, revision, "none"),
		Date:    cmp.Or(injected.Date, settings["vcs.time"], "unknown"),
		BuiltBy: cmp.Or(injected.BuiltBy, "unknown"),
	}
}

func CheckForUpdates(ctx context.Context, apiURL, org, repo string) (UpdateStatus, error) {
	if org == "" || repo == "" {
		return 0, fmt.Errorf("organization and repository names are required")
	}

	logEvent := log.Info()

	if Version != "" {
		logEvent.Str("version", Version)
	}
	if Commit != "" && Commit != "none" {
		logEvent.Str("commit", Commit)
	}
	if Date != "" && Date != "unknown" {
		logEvent.Str("buildDate", Date)
	}
	if BuiltBy != "" && BuiltBy != "unknown" {
		logEvent.Str("builtBy", BuiltBy)
	}

	logEvent.Msg(fmt.Sprintf("%s version info", repo))

	client := &http.Client{Timeout: defaultTimeout}
	url := fmt.Sprintf("%s/repos/%s/%s/releases/latest", strings.TrimSuffix(apiURL, "/"), org, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, fmt.Errorf("creating request: %w", err)
	}

	req.Header.Set("Accept", "application/vnd.github.v3+json")
	req.Header.Set("User-Agent", fmt.Sprintf("%s/%s", repo, Version))

	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("checking updates: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("GitHub API request failed: %s", resp.Status)
	}

	var release struct {
		TagName     string    `json:"tag_name"`
		PublishedAt time.Time `json:"published_at"`
		HTMLURL     string    `json:"html_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return 0, fmt.Errorf("failed to parse GitHub response: %w", err)
	}

	if Version == "dev" {
		log.Info().
			Str("current", Version).
			Str("latest", release.TagName).
			Time("publishedAt", release.PublishedAt).
			Str("updateUrl", release.HTMLURL).
			Msg("development version - skipping update check")
		return DevBuild, nil
	}

	latestVersion := strings.TrimPrefix(release.TagName, "v")
	currentVersion := strings.TrimPrefix(Version, "v")

	currentVer, err := semver.NewVersion(currentVersion)
	if err != nil {
		return 0, fmt.Errorf("invalid current version format: %w", err)
	}

	latestVer, err := semver.NewVersion(latestVersion)
	if err != nil {
		return 0, fmt.Errorf("invalid latest version format: %w", err)
	}

	if currentVer.LessThan(latestVer) {
		log.Info().
			Str("current", Version).
			Str("latest", release.TagName).
			Time("publishedAt", release.PublishedAt).
			Str("updateUrl", release.HTMLURL).
			Msg("update available")
		return UpdateAvailable, nil
	}

	log.Info().
		Time("publishedAt", release.PublishedAt).
		Msg("you are running the latest version")
	return UpToDate, nil
}
