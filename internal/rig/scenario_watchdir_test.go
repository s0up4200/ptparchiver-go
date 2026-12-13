package rig_test

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

type watchContainer struct {
	name string
	dir  string
}

func watchConfig(t *testing.T, ptp *rig.FakePTP, names ...string) (rig.Config, []watchContainer) {
	t.Helper()
	var containers []watchContainer
	var yaml strings.Builder
	fmt.Fprintf(&yaml, "apiUser: %s\napiKey: %s\nbaseUrl: %s\nfetchSleep: 0\ncontainers:\n", rig.APIUser, rig.APIKey, ptp.URL())
	for _, name := range names {
		container := watchContainer{name: name, dir: t.TempDir()}
		containers = append(containers, container)
		fmt.Fprintf(&yaml, "  %s:\n    size: 5T\n    maxStalled: 3\n    watchDir: %s\n", name, rig.QuoteYAML(container.dir))
	}
	cfg, err := rig.CheckConfig(yaml.String())
	if err != nil {
		t.Fatalf("CheckConfig: %v", err)
	}
	return cfg, containers
}

func payloadTorrent(t *testing.T, name string, size int) rig.Torrent {
	t.Helper()
	torrent, err := rig.PayloadTorrent(name, size)
	if err != nil {
		t.Fatalf("PayloadTorrent: %v", err)
	}
	return torrent
}

func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return names
}

func assertOnlyFile(t *testing.T, dir, name string, want []byte) {
	t.Helper()
	if got := filesIn(t, dir); len(got) != 1 || got[0] != name {
		t.Fatalf("watch directory holds %q, want only %q", got, name)
	}
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s holds %d bytes that differ from the %d bytes PTP served", name, len(got), len(want))
	}
}

func TestFetchSavesTheServedTorrentInTheWatchDirectory(t *testing.T) {
	t.Parallel()
	ptp := rig.NewFakePTP(t)
	cfg, containers := watchConfig(t, ptp, "films")
	torrent := payloadTorrent(t, "Some.Film.1999", 40_000)
	ptp.Script("films", rig.Assign("4242", torrent))

	result := rig.Fetch(t, cfg, "films")

	if result.ExitCode != 0 {
		t.Fatalf("exit code = %d, want 0", result.ExitCode)
	}
	assertOnlyFile(t, containers[0].dir, "Some.Film.1999.4242.torrent", torrent.Data)
}

func TestFetchSendsTheContainerAndTheCredentialsToPTP(t *testing.T) {
	t.Parallel()
	ptp := rig.NewFakePTP(t)
	cfg, _ := watchConfig(t, ptp, "films")
	ptp.Script("films", rig.Assign("4242", payloadTorrent(t, "Some.Film.1999", 40_000)))

	rig.Fetch(t, cfg, "films")

	fetches := ptp.RequestsTo("/archive.php")
	if len(fetches) != 1 {
		t.Fatalf("PTP got %d fetch requests, want 1", len(fetches))
	}
	for key, want := range map[string]string{"ContainerName": "films", "ContainerSize": "5T", "MaxStalled": "3"} {
		if got := fetches[0].Query.Get(key); got != want {
			t.Errorf("fetch request has %s=%q, want %q", key, got, want)
		}
	}
	downloads := ptp.RequestsTo("/torrents.php")
	if len(downloads) != 1 || downloads[0].Query.Get("id") != "4242" {
		t.Fatalf("PTP got downloads %v, want one of torrent 4242", downloads)
	}
	for _, request := range append(fetches, downloads...) {
		if request.APIUser != rig.APIUser || request.APIKey != rig.APIKey {
			t.Errorf("%s carries credentials %q and %q, want the rig values", request.Path, request.APIUser, request.APIKey)
		}
	}
}

func TestSecondFetchOfTheSameTorrentKeepsTheFirstFile(t *testing.T) {
	t.Parallel()
	ptp := rig.NewFakePTP(t)
	cfg, containers := watchConfig(t, ptp, "films")
	first := payloadTorrent(t, "Some.Film.1999", 40_000)
	second := payloadTorrent(t, "Some.Film.1999", 50_000)
	ptp.Script("films", rig.Assign("4242", first), rig.Assign("4242", second))

	if result := rig.Fetch(t, cfg, "films"); result.ExitCode != 0 {
		t.Fatalf("first fetch: exit code = %d, want 0", result.ExitCode)
	}
	result := rig.Fetch(t, cfg, "films")

	if result.ExitCode == 0 {
		t.Error("second fetch: exit code = 0, want an error")
	}
	assertOnlyFile(t, containers[0].dir, "Some.Film.1999.4242.torrent", first.Data)
}

func TestFailedFetchSavesNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		answer        rig.Answer
		outputNamesID string
	}{
		{name: "PTP error", answer: rig.PTPError("no torrents left")},
		{name: "PTP error as message", answer: rig.PTPMessage("try again later")},
		{name: "HTTP error", answer: rig.HTTPStatus(http.StatusServiceUnavailable, "maintenance")},
		{name: "failed download", answer: rig.AssignWithDownload("4242", http.StatusNotFound, []byte("gone")), outputNamesID: "4242"},
		{name: "download is not a torrent", answer: rig.AssignWithDownload("4343", http.StatusOK, []byte("<html>log in</html>")), outputNamesID: "4343"},
		{name: "assignment without ID", answer: rig.Assign("", payloadTorrent(t, "Some.Film.1999", 40_000))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ptp := rig.NewFakePTP(t)
			cfg, containers := watchConfig(t, ptp, "films")
			ptp.Script("films", tt.answer)

			result := rig.Fetch(t, cfg, "films")

			if result.ExitCode == 0 {
				t.Error("exit code = 0, want an error")
			}
			if got := filesIn(t, containers[0].dir); len(got) != 0 {
				t.Errorf("watch directory holds %q, want nothing", got)
			}
			if !strings.Contains(result.Output, tt.outputNamesID) {
				t.Errorf("output does not name torrent %s", tt.outputNamesID)
			}
		})
	}
}

func TestNewerScriptVersionStillSavesTheTorrent(t *testing.T) {
	t.Parallel()
	ptp := rig.NewFakePTP(t)
	cfg, containers := watchConfig(t, ptp, "films")
	torrent := payloadTorrent(t, "Some.Film.1999", 40_000)
	ptp.Script("films", rig.AssignWithScriptVersion("4242", torrent, "99.0"))

	result := rig.Fetch(t, cfg, "films")

	if result.ExitCode != 0 {
		t.Fatalf("exit code = %d, want 0", result.ExitCode)
	}
	assertOnlyFile(t, containers[0].dir, "Some.Film.1999.4242.torrent", torrent.Data)
}

func TestFetchOfAllContainersWaitsFiveSecondsBetweenPTPRequests(t *testing.T) {
	t.Parallel()
	ptp := rig.NewFakePTP(t)
	cfg, containers := watchConfig(t, ptp, "films", "shows")
	film := payloadTorrent(t, "Some.Film.1999", 40_000)
	show := payloadTorrent(t, "Some.Show.S01", 40_000)
	ptp.Script("films", rig.Assign("4242", film))
	ptp.Script("shows", rig.Assign("4343", show))

	rig.FetchAll(t, cfg)

	assertOnlyFile(t, containers[0].dir, "Some.Film.1999.4242.torrent", film.Data)
	assertOnlyFile(t, containers[1].dir, "Some.Show.S01.4343.torrent", show.Data)
	fetches := ptp.RequestsTo("/archive.php")
	if len(fetches) != 2 {
		t.Fatalf("PTP got %d fetch requests, want 2", len(fetches))
	}
	if gap := fetches[1].Time.Sub(fetches[0].Time); gap < 5*time.Second {
		t.Errorf("fetch requests are %s apart, want at least 5s", gap)
	}
}

func TestRunFetchesAtStartAndKeepsRunning(t *testing.T) {
	t.Parallel()
	ptp := rig.NewFakePTP(t)
	cfg, containers := watchConfig(t, ptp, "films")
	torrent := payloadTorrent(t, "Some.Film.1999", 40_000)
	ptp.Script("films", rig.Assign("4242", torrent))

	service := rig.StartRun(t, cfg)

	rig.WaitFor(t, "only the torrent in the watch directory", func() bool {
		files := filesIn(t, containers[0].dir)
		return len(files) == 1 && files[0] == "Some.Film.1999.4242.torrent"
	})
	if service.Exited(2 * time.Second) {
		t.Fatalf("run exited on its own with code %d", service.Stop().ExitCode)
	}
	service.Stop()
	assertOnlyFile(t, containers[0].dir, "Some.Film.1999.4242.torrent", torrent.Data)
	if fetches := ptp.RequestsTo("/archive.php"); len(fetches) != 1 {
		t.Errorf("PTP got %d fetch requests, want 1", len(fetches))
	}
}
