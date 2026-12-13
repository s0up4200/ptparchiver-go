package rig_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

var colourCode = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func assertEveryLineCarriesMode(t *testing.T, output, mode string) {
	t.Helper()
	lines := strings.FieldsFunc(colourCode.ReplaceAllString(output, ""), func(r rune) bool { return r == '\n' || r == '\r' })
	if len(lines) == 0 {
		t.Fatal("ptparchiver wrote no output, want log lines")
	}
	for _, line := range lines {
		if !strings.Contains(line+" ", " mode="+mode+" ") {
			t.Errorf("output line without mode=%s: %s", mode, line)
		}
	}
}

func TestEveryLogLineOfFetchCarriesTheModeFetch(t *testing.T) {
	t.Parallel()
	ptp := rig.NewFakePTP(t)
	cfg, containers := watchConfig(t, ptp, "films")
	torrent := payloadTorrent(t, "Some.Film.1999", 40_000)
	ptp.Script("films", rig.AssignWithScriptVersion("4242", torrent, "99.0"))

	result := rig.Fetch(t, cfg, "films")

	if result.ExitCode != 0 {
		t.Errorf("exit code = %d, want 0", result.ExitCode)
	}
	assertOnlyFile(t, containers[0].dir, "Some.Film.1999.4242.torrent", torrent.Data)
	assertEveryLineCarriesMode(t, result.Output, "fetch")
}

func TestEveryLogLineOfRunCarriesTheModeRun(t *testing.T) {
	t.Parallel()
	ptp := rig.NewFakePTP(t)
	cfg, containers := watchConfig(t, ptp, "films")
	torrent := payloadTorrent(t, "Some.Film.1999", 40_000)
	ptp.Script("films", rig.AssignWithScriptVersion("4242", torrent, "99.0"))
	service := rig.StartRun(t, cfg)
	rig.WaitFor(t, "the torrent of the first cycle in the watch directory", func() bool {
		return len(filesIn(t, containers[0].dir)) == 1
	})

	result := service.Stop()

	assertEveryLineCarriesMode(t, result.Output, "run")
}
