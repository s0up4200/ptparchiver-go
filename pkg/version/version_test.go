package version

import (
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"strings"
	"testing"
)

func withVersion(t *testing.T, v string) {
	t.Helper()
	old := Version
	Version = v
	t.Cleanup(func() { Version = old })
}

func releaseServer(t *testing.T, status int, tag string) (*httptest.Server, *string) {
	t.Helper()
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"tag_name":"` + tag + `","published_at":"2026-11-01T00:00:00Z","html_url":"https://example.invalid/release"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &gotPath
}

func TestCheckForUpdatesReportsNewerRelease(t *testing.T) {
	withVersion(t, "v1.2.0")
	srv, gotPath := releaseServer(t, http.StatusOK, "v1.3.0")

	status, err := CheckForUpdates(t.Context(), srv.URL, "owner", "repo")
	if err != nil {
		t.Fatalf("CheckForUpdates: %v", err)
	}
	if status != UpdateAvailable {
		t.Errorf("status = %v, want %v", status, UpdateAvailable)
	}
	if *gotPath != "/repos/owner/repo/releases/latest" {
		t.Errorf("request path = %q, want /repos/owner/repo/releases/latest", *gotPath)
	}
}

func TestCheckForUpdatesReportsUpToDate(t *testing.T) {
	for _, current := range []string{"v1.3.0", "1.4.0"} {
		t.Run(current, func(t *testing.T) {
			withVersion(t, current)
			srv, _ := releaseServer(t, http.StatusOK, "v1.3.0")

			status, err := CheckForUpdates(t.Context(), srv.URL, "owner", "repo")
			if err != nil {
				t.Fatalf("CheckForUpdates: %v", err)
			}
			if status != UpToDate {
				t.Errorf("status = %v, want %v", status, UpToDate)
			}
		})
	}
}

func TestCheckForUpdatesSkipsComparisonForDevBuild(t *testing.T) {
	withVersion(t, "dev")
	srv, _ := releaseServer(t, http.StatusOK, "v1.3.0")

	status, err := CheckForUpdates(t.Context(), srv.URL, "owner", "repo")
	if err != nil {
		t.Fatalf("CheckForUpdates: %v", err)
	}
	if status != DevBuild {
		t.Errorf("status = %v, want %v", status, DevBuild)
	}
}

func TestCheckForUpdatesFailsOnNon200(t *testing.T) {
	withVersion(t, "v1.2.0")
	srv, _ := releaseServer(t, http.StatusForbidden, "v1.3.0")

	status, err := CheckForUpdates(t.Context(), srv.URL, "owner", "repo")
	if err == nil {
		t.Fatalf("CheckForUpdates returned status %v and no error, want an error", status)
	}
	if !strings.Contains(err.Error(), "403") {
		t.Errorf("error = %q, want it to name the 403 status", err)
	}
}

func TestResolveBuildInfoUsesPlaceholdersWithoutVCSSettings(t *testing.T) {
	cases := map[string]*debug.BuildInfo{
		"no build info": nil,
		"devel, no vcs": {Main: debug.Module{Version: "(devel)"}},
	}
	for name, info := range cases {
		t.Run(name, func(t *testing.T) {
			got := resolveBuildInfo(metadata{}, info)

			want := metadata{Version: "dev", Commit: "none", Date: "unknown", BuiltBy: "unknown"}
			if got != want {
				t.Errorf("resolveBuildInfo = %+v, want %+v", got, want)
			}
		})
	}
}

var vcsBuildInfo = &debug.BuildInfo{
	Main: debug.Module{Version: "v1.2.3"},
	Settings: []debug.BuildSetting{
		{Key: "vcs.revision", Value: "0123456789abcdef"},
		{Key: "vcs.time", Value: "2026-11-01T12:00:00Z"},
	},
}

func TestResolveBuildInfoReadsVCSSettings(t *testing.T) {
	got := resolveBuildInfo(metadata{}, vcsBuildInfo)

	want := metadata{Version: "v1.2.3", Commit: "0123456", Date: "2026-11-01T12:00:00Z", BuiltBy: "unknown"}
	if got != want {
		t.Errorf("resolveBuildInfo = %+v, want %+v", got, want)
	}
}

func TestResolveBuildInfoKeepsInjectedValues(t *testing.T) {
	injected := metadata{Version: "v2.0.0", Commit: "abc1234", Date: "2026-12-01T00:00:00Z", BuiltBy: "ci"}

	got := resolveBuildInfo(injected, vcsBuildInfo)

	if got != injected {
		t.Errorf("resolveBuildInfo = %+v, want %+v", got, injected)
	}
}
