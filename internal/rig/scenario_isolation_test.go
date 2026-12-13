package rig_test

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

func configWithAnUnreachableClient(t *testing.T, ptp *rig.FakePTP) (rig.Config, string) {
	t.Helper()
	dir := t.TempDir()
	yaml := fmt.Sprintf("apiUser: %s\napiKey: %s\nbaseUrl: %s\nfetchSleep: 0\n", rig.APIUser, rig.APIKey, ptp.URL()) +
		"qbittorrent:\n  down:\n    url: http://127.0.0.1:1\n    username: admin\n    password: adminadmin\n" +
		"containers:\n  films:\n    size: 5T\n    client: down\n" +
		"  shows:\n    size: 5T\n    watchDir: " + rig.QuoteYAML(dir) + "\n"
	cfg, err := rig.CheckConfig(yaml)
	if err != nil {
		t.Fatalf("CheckConfig: %v", err)
	}
	return cfg, dir
}

func TestFetchOfOneContainerWorksWhileTheClientOfAnotherIsUnreachable(t *testing.T) {
	t.Parallel()
	ptp := rig.NewFakePTP(t)
	cfg, dir := configWithAnUnreachableClient(t, ptp)
	show := payloadTorrent(t, "Some.Show.S01", 40_000)
	ptp.Script("shows", rig.Assign("4343", show))

	result := rig.Fetch(t, cfg, "shows")

	if result.ExitCode != 0 {
		t.Errorf("exit code = %d, want 0", result.ExitCode)
	}
	assertOnlyFile(t, dir, "Some.Show.S01.4343.torrent", show.Data)
}

func TestFetchOfAllContainersGoesOnPastAnUnreachableClientAndReportsIt(t *testing.T) {
	t.Parallel()
	ptp := rig.NewFakePTP(t)
	cfg, dir := configWithAnUnreachableClient(t, ptp)
	show := payloadTorrent(t, "Some.Show.S01", 40_000)
	ptp.Script("shows", rig.Assign("4343", show))

	result := rig.FetchAll(t, cfg)

	if result.ExitCode == 0 {
		t.Error("exit code = 0, want an error for the container with the unreachable client")
	}
	assertOnlyFile(t, dir, "Some.Show.S01.4343.torrent", show.Data)
	if fetches := ptp.RequestsTo("/archive.php"); len(fetches) != 1 || fetches[0].Query.Get("ContainerName") != "shows" {
		t.Errorf("PTP got the fetch requests %+v, want one for shows", fetches)
	}
}

func TestRunStopsWithExitCodeZeroOnSIGTERMWhileItWaits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot send SIGTERM to a child process")
	}
	t.Parallel()
	ptp := rig.NewFakePTP(t)
	cfg, containers := watchConfig(t, ptp, "films")
	torrent := payloadTorrent(t, "Some.Film.1999", 40_000)
	ptp.Script("films", rig.Assign("4242", torrent))
	service := rig.StartRun(t, cfg)
	rig.WaitFor(t, "the torrent of the first cycle in the watch directory", func() bool {
		return len(filesIn(t, containers[0].dir)) == 1
	})

	service.Terminate(t)

	if result := service.Wait(t); result.ExitCode != 0 {
		t.Errorf("exit code = %d, want 0", result.ExitCode)
	}
	assertOnlyFile(t, containers[0].dir, "Some.Film.1999.4242.torrent", torrent.Data)
}

func TestRunAddsTheAssignedTorrentWhenSIGTERMArrivesDuringThePTPRequest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot send SIGTERM to a child process")
	}
	t.Parallel()
	ptp := rig.NewFakePTP(t)
	cfg, containers := watchConfig(t, ptp, "films")
	torrent := payloadTorrent(t, "Some.Film.1999", 40_000)
	started := make(chan *rig.Service, 1)
	ptp.Script("films", rig.Assign("4242", torrent).After(func() {
		service := <-started
		service.Terminate(t)
	}))

	service := rig.StartRun(t, cfg)
	started <- service

	if result := service.Wait(t); result.ExitCode != 0 {
		t.Errorf("exit code = %d, want 0", result.ExitCode)
	}
	assertOnlyFile(t, containers[0].dir, "Some.Film.1999.4242.torrent", torrent.Data)
}
