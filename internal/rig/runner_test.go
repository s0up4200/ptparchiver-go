package rig_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

type refusal string

type refusalRecorder struct {
	testing.TB
}

func (refusalRecorder) Fatal(args ...any) {
	panic(refusal(fmt.Sprint(args...)))
}

func (refusalRecorder) Fatalf(format string, args ...any) {
	panic(refusal(fmt.Sprintf(format, args...)))
}

func refusalOf(t *testing.T, start func(testing.TB)) (message string) {
	t.Helper()
	defer func() {
		if recovered := recover(); recovered != nil {
			got, ok := recovered.(refusal)
			if !ok {
				panic(recovered)
			}
			message = string(got)
		}
	}()
	start(refusalRecorder{TB: t})
	return ""
}

func TestRunnerRefusesAConfigThatSkippedTheGuard(t *testing.T) {
	starts := map[string]func(testing.TB){
		"fetch":     func(tb testing.TB) { rig.Fetch(tb, rig.Config{}, "films") },
		"fetch all": func(tb testing.TB) { rig.FetchAll(tb, rig.Config{}) },
		"run":       func(tb testing.TB) { rig.StartRun(tb, rig.Config{}).Stop() },
	}
	for name, start := range starts {
		t.Run(name, func(t *testing.T) {
			if got := refusalOf(t, start); !strings.Contains(got, "CheckConfig") {
				t.Errorf("refusal = %q, want one that names CheckConfig", got)
			}
		})
	}
}

func TestRunnerRefusesFreeArguments(t *testing.T) {
	ptp := rig.NewFakePTP(t)
	cfg, _ := watchConfig(t, ptp, "films")
	for _, container := range []string{"", "--help", "-h", "--config=/etc/passwd"} {
		t.Run(container, func(t *testing.T) {
			got := refusalOf(t, func(tb testing.TB) { rig.Fetch(tb, cfg, container) })
			if !strings.Contains(got, "container name") {
				t.Errorf("refusal = %q, want one about the container name", got)
			}
		})
	}
}
