package rig

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const KeepEnv = "RIG_KEEP"

//go:embed compose.yaml
var composeFile []byte

type composeProject struct {
	mu      sync.Mutex
	name    string
	started map[string]bool
}

var containers composeProject

func (p *composeProject) run(args ...string) ([]byte, error) {
	cmd := exec.Command("docker", append([]string{"compose", "-f", "-", "-p", p.name}, args...)...)
	cmd.Stdin = bytes.NewReader(composeFile)
	return cmd.CombinedOutput()
}

func (p *composeProject) start(t testing.TB, service string) {
	t.Helper()
	if !containersEnabled {
		t.Fatal("a scenario that needs a container must sit behind the build tag rig: run make rig")
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.name == "" {
		if out, err := exec.Command("docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput(); err != nil {
			t.Fatalf("the rig needs a working Docker, and docker info failed: %v\n%s", err, out)
		}
		p.name = "ptparchiver-rig-" + strings.ToLower(rand.Text()[:8])
		p.started = make(map[string]bool)
		fmt.Fprintf(os.Stderr, "rig: compose project %s\n", p.name)
	}
	if p.started[service] {
		return
	}
	if out, err := p.run("up", "--detach", service); err != nil {
		t.Fatalf("start rig container %s: %v\n%s", service, err, out)
	}
	p.started[service] = true
}

func (p *composeProject) hostAddress(t testing.TB, service string, port int) netip.AddrPort {
	t.Helper()
	p.start(t, service)
	out, err := p.run("port", service, strconv.Itoa(port))
	if err != nil {
		t.Fatalf("published port %d of rig container %s: %v\n%s", port, service, err, out)
	}
	address, err := netip.ParseAddrPort(strings.TrimSpace(string(out)))
	if err != nil || !address.Addr().IsLoopback() {
		t.Fatalf("rig container %s publishes port %d on %q, want a loopback address", service, port, out)
	}
	return address
}

func (p *composeProject) exec(t testing.TB, service, user string, stdin []byte, command ...string) {
	t.Helper()
	args := append([]string{"exec", "--interactive", "--user", user, p.containerID(t, service)}, command...)
	cmd := exec.Command("docker", args...)
	cmd.Stdin = bytes.NewReader(stdin)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run %s in rig container %s: %v\n%s", command[0], service, err, out)
	}
}

func (p *composeProject) networkAddress(t testing.TB, service string) netip.Addr {
	t.Helper()
	format := "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}"
	out, err := exec.Command("docker", "inspect", "--format", format, p.containerID(t, service)).CombinedOutput()
	if err != nil {
		t.Fatalf("read the network address of rig container %s: %v\n%s", service, err, out)
	}
	address, err := netip.ParseAddr(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("rig container %s has the network address %q: %v", service, out, err)
	}
	return address
}

func (p *composeProject) containerID(t testing.TB, service string) string {
	t.Helper()
	p.start(t, service)
	id, err := p.run("ps", "--quiet", service)
	if err != nil || len(bytes.Fields(id)) != 1 {
		t.Fatalf("find rig container %s: %v\n%s", service, err, id)
	}
	return string(bytes.TrimSpace(id))
}

func (p *composeProject) logsOnFailure(t testing.TB, service string) {
	t.Helper()
	since := time.Now()
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		out, err := p.run("logs", "--no-color", "--since", since.UTC().Format(time.RFC3339), service)
		if err != nil {
			t.Logf("logs of rig container %s: %v", service, err)
		}
		t.Logf("logs of rig container %s:\n%s", service, out)
	})
}

func (p *composeProject) remove() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.name == "" {
		return
	}
	removal := "docker compose -p " + p.name + " down --volumes"
	if os.Getenv(KeepEnv) == "1" {
		fmt.Fprintf(os.Stderr, "rig: containers kept, remove them with: %s\n", removal)
		return
	}
	if out, err := exec.Command("docker", "compose", "-p", p.name, "down", "--volumes").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "rig: could not remove the containers, run: %s\n%v\n%s\n", removal, err, out)
	}
}
