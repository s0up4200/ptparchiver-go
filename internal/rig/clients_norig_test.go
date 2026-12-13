//go:build !rig

package rig_test

import (
	"strings"
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

func containerClients() []clientCase {
	return nil
}

func TestContainersNeedTheRigBuildTag(t *testing.T) {
	got := refusalOf(t, func(tb testing.TB) { rig.QBittorrent(tb, rig.QBittorrent531) })
	if !strings.Contains(got, "build tag rig") {
		t.Errorf("refusal = %q, want one that names the build tag rig", got)
	}
}
