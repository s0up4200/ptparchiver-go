package rig

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const (
	BinaryEnv    = "PTPARCHIVER_BIN"
	KnownBugsEnv = "RIG_KNOWN_BUGS"

	closedProxy  = "http://127.0.0.1:1"
	fetchTimeout = 2 * time.Minute
	pollInterval = 50 * time.Millisecond
	waitDeadline = 30 * time.Second
)

type Result struct {
	ExitCode int
	Output   string
}

type Service struct {
	process *process
}

var (
	mainRunning atomic.Bool
	buildDir    string
	binaryPath  = sync.OnceValues(resolveBinary)
)

func Main(m *testing.M) {
	mainRunning.Store(true)
	cleanUp := sync.OnceFunc(func() {
		containers.remove()
		if buildDir != "" {
			os.RemoveAll(buildDir)
		}
	})
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-interrupted
		cleanUp()
		os.Exit(1)
	}()

	code := m.Run()
	cleanUp()
	os.Exit(code)
}

func Fetch(t testing.TB, cfg Config, container string) Result {
	t.Helper()
	if container == "" || strings.HasPrefix(container, "-") {
		t.Fatalf("rig refuses container name %q", container)
	}
	return start(t, cfg, "fetch", container).wait(t)
}

func FetchAll(t testing.TB, cfg Config) Result {
	t.Helper()
	return start(t, cfg, "fetch").wait(t)
}

func StartRun(t testing.TB, cfg Config) *Service {
	t.Helper()
	return &Service{process: start(t, cfg, "run")}
}

func (s *Service) Exited(within time.Duration) bool {
	select {
	case <-s.process.done:
		return true
	case <-time.After(within):
		return false
	}
}

func (s *Service) Stop() Result {
	s.process.kill()
	return s.process.result()
}

func (s *Service) Terminate(t testing.TB) {
	t.Helper()
	if err := s.process.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Errorf("send SIGTERM to ptparchiver run: %v", err)
	}
}

func (s *Service) Wait(t testing.TB) Result {
	t.Helper()
	return s.process.wait(t)
}

func KnownBug(t testing.TB, issue int) {
	t.Helper()
	if os.Getenv(KnownBugsEnv) != "1" {
		t.Skipf("issue #%d is open, and this scenario fails until it is fixed: %s=1 runs it", issue, KnownBugsEnv)
	}
}

func WaitFor(t testing.TB, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitDeadline)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("gave up after %s waiting for %s", waitDeadline, what)
		}
		time.Sleep(pollInterval)
	}
}

type process struct {
	cmd    *exec.Cmd
	output *syncBuffer
	done   chan struct{}
}

func start(t testing.TB, cfg Config, args ...string) *process {
	t.Helper()
	if cfg.yaml == nil {
		t.Fatal("rig starts ptparchiver only with a config from CheckConfig")
	}
	binary, err := binaryPath()
	if err != nil {
		t.Fatalf("rig binary: %v", err)
	}

	root := t.TempDir()
	dirs := make(map[string]string)
	for _, name := range []string{"home", "config", "work", "tmp"} {
		dirs[name] = filepath.Join(root, name)
		if err := os.Mkdir(dirs[name], 0o700); err != nil {
			t.Fatalf("rig child directory: %v", err)
		}
	}
	configPath := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(configPath, cfg.yaml, 0o600); err != nil {
		t.Fatalf("rig config file: %v", err)
	}

	p := &process{
		cmd:    exec.Command(binary, append([]string{"--config", configPath}, args...)...),
		output: &syncBuffer{},
		done:   make(chan struct{}),
	}
	p.cmd.Dir = dirs["work"]
	p.cmd.Env = childEnv(dirs)
	p.cmd.Stdout = p.output
	p.cmd.Stderr = p.output
	if err := p.cmd.Start(); err != nil {
		t.Fatalf("start ptparchiver: %v", err)
	}
	go func() {
		p.cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		p.kill()
		if t.Failed() {
			t.Logf("output of ptparchiver %s:\n%s", strings.Join(args, " "), p.output.String())
		}
	})
	return p
}

func childEnv(dirs map[string]string) []string {
	env := []string{
		"HOME=" + dirs["home"],
		"USERPROFILE=" + dirs["home"],
		"XDG_CONFIG_HOME=" + dirs["config"],
		"APPDATA=" + dirs["config"],
		"LOCALAPPDATA=" + dirs["config"],
		"TMPDIR=" + dirs["tmp"],
		"TMP=" + dirs["tmp"],
		"TEMP=" + dirs["tmp"],
		"HTTP_PROXY=" + closedProxy,
		"HTTPS_PROXY=" + closedProxy,
		"NO_PROXY=127.0.0.1,::1",
	}
	if systemRoot, ok := os.LookupEnv("SYSTEMROOT"); ok {
		env = append(env, "SYSTEMROOT="+systemRoot)
	}
	return env
}

func (p *process) wait(t testing.TB) Result {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(fetchTimeout):
		p.kill()
		t.Fatalf("ptparchiver did not exit within %s", fetchTimeout)
	}
	return p.result()
}

func (p *process) kill() {
	p.cmd.Process.Kill()
	<-p.done
}

func (p *process) result() Result {
	return Result{ExitCode: p.cmd.ProcessState.ExitCode(), Output: p.output.String()}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(data)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func resolveBinary() (string, error) {
	if existing := os.Getenv(BinaryEnv); existing != "" {
		if !testCountIsSet() {
			return "", fmt.Errorf("%s needs go test -count=1, because go test cannot see a replaced binary and would show a cached result", BinaryEnv)
		}
		path, err := filepath.Abs(existing)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(path); err != nil {
			return "", fmt.Errorf("%s: %w", BinaryEnv, err)
		}
		return path, nil
	}
	if !mainRunning.Load() {
		return "", errors.New("TestMain of this package must call rig.Main, which removes the built binary")
	}

	moduleRoot, err := findModuleRoot()
	if err != nil {
		return "", err
	}
	if err := invalidateTestCacheWhenSourcesChange(moduleRoot); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "ptparchiver-rig-")
	if err != nil {
		return "", err
	}
	buildDir = dir

	binary := filepath.Join(dir, "ptparchiver")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	args := []string{"build"}
	if raceEnabled {
		args = append(args, "-race")
	}
	build := exec.Command("go", append(args, "-o", binary, "./cmd/ptparchiver")...)
	build.Dir = moduleRoot
	if out, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build ptparchiver: %w\n%s", err, out)
	}
	return binary, nil
}

func testCountIsSet() bool {
	set := false
	flag.Visit(func(f *flag.Flag) {
		set = set || f.Name == "test.count"
	})
	return set
}

func invalidateTestCacheWhenSourcesChange(moduleRoot string) error {
	return filepath.WalkDir(moduleRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && path != moduleRoot && strings.HasPrefix(entry.Name(), ".") {
			return filepath.SkipDir
		}
		return nil
	})
}

func findModuleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("no go.mod above the working directory")
		}
		dir = parent
	}
}
