package applet

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	logBufferBytes = 64 << 10
	stopTimeout    = 3 * time.Second
	rpcPortalAddr  = "127.0.0.1:15888"
)

// logBuffer keeps the last 64 KiB of core output in RAM (no flash writes).
type logBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	if len(l.buf) > l.max {
		trimmed := make([]byte, l.max)
		copy(trimmed, l.buf[len(l.buf)-l.max:])
		l.buf = trimmed
	}
	return len(p), nil
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]byte, len(l.buf))
	copy(out, l.buf)
	return string(out)
}

// SupervisorSnapshot is a lock-free view of the core process state.
type SupervisorSnapshot struct {
	Running     bool
	PID         int
	Restarts    int
	LastError   string
	CorePresent bool
	CoreVersion string
	TUNPresent  bool
	ConfigReady bool
}

// Supervisor runs easytier-core as a supervised child process.
type Supervisor struct {
	coreBin    string
	runtimeDir string
	store      *Store
	logs       *logBuffer

	mu       sync.Mutex
	pid      int
	running  bool
	restarts int
	lastErr  string
	version  string
	started  bool
	stopping bool

	verOnce  sync.Once
	isMini   bool
	reloadCh chan struct{}
	stopCh   chan struct{}
	done     chan struct{}

	hookMu sync.Mutex // serializes net_up / net_down hooks
}

func NewSupervisor(coreBin, runtimeDir string, store *Store) *Supervisor {
	return &Supervisor{
		coreBin:    coreBin,
		runtimeDir: runtimeDir,
		store:      store,
		logs:       &logBuffer{max: logBufferBytes},
		reloadCh:   make(chan struct{}, 1),
		stopCh:     make(chan struct{}),
		done:       make(chan struct{}),
	}
}

func (s *Supervisor) Start() {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.mu.Unlock()
	go s.loop()
}

// RequestRestart asks the loop to re-render config and restart the core.
func (s *Supervisor) RequestRestart() {
	s.mu.Lock()
	ok := s.started && !s.stopping
	s.mu.Unlock()
	if !ok {
		return
	}
	select {
	case s.reloadCh <- struct{}{}:
	default:
	}
}

// Stop terminates the core process (SIGTERM, then SIGKILL) and waits for exit.
func (s *Supervisor) Stop() {
	s.mu.Lock()
	if !s.started || s.stopping {
		s.mu.Unlock()
		return
	}
	s.stopping = true
	s.mu.Unlock()
	close(s.stopCh)
	select {
	case <-s.done:
	case <-time.After(stopTimeout + 3*time.Second):
	}
}

func (s *Supervisor) Logs() string { return s.logs.String() }

func (s *Supervisor) Snapshot() SupervisorSnapshot {
	s.mu.Lock()
	snap := SupervisorSnapshot{
		Running:     s.running,
		PID:         s.pid,
		Restarts:    s.restarts,
		LastError:   s.lastErr,
		CoreVersion: s.version,
	}
	s.mu.Unlock()
	snap.CorePresent = fileExists(s.coreBin)
	// /sys/class/net/<dev> is a directory (symlink), so use os.Stat directly.
	if _, err := os.Stat("/sys/class/net/" + DefaultDevName); err == nil {
		snap.TUNPresent = true
	}
	snap.ConfigReady = validateSettings(s.store.Get()) == nil
	return snap
}

func (s *Supervisor) setRunning(pid int) {
	s.mu.Lock()
	s.running = true
	s.pid = pid
	s.lastErr = ""
	s.mu.Unlock()
}

func (s *Supervisor) setStopped(errMsg string) {
	s.mu.Lock()
	s.running = false
	s.pid = 0
	s.lastErr = errMsg
	s.mu.Unlock()
}

func (s *Supervisor) setRestart(errMsg string) {
	s.mu.Lock()
	s.running = false
	s.pid = 0
	s.lastErr = errMsg
	s.restarts++
	s.mu.Unlock()
}

func (s *Supervisor) setVersion(v string) {
	s.mu.Lock()
	s.version = v
	s.mu.Unlock()
}

func (s *Supervisor) logf(format string, args ...any) {
	log.Printf("easytier: "+format, args...)
}

func (s *Supervisor) drainReload() {
	for {
		select {
		case <-s.reloadCh:
		default:
			return
		}
	}
}

// waitIdle blocks until settings change or the plugin stops.
// Returns false when the plugin must exit.
func (s *Supervisor) waitIdle() bool {
	select {
	case <-s.stopCh:
		return false
	case <-s.reloadCh:
		return true
	}
}

// sleep waits for the retry backoff; settings change or stop cut it short.
func (s *Supervisor) sleep(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-s.stopCh:
		return false
	case <-s.reloadCh:
		return true
	case <-t.C:
		return true
	}
}

func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > 30*time.Second {
		return 30 * time.Second
	}
	return d
}

func (s *Supervisor) loop() {
	defer close(s.done)
	backoff := time.Second
	for {
		select {
		case <-s.stopCh:
			return
		default:
		}
		s.drainReload()

		cfgPath, err := s.prepareConfig()
		if err == nil && !fileExists(s.coreBin) {
			err = fmt.Errorf("未找到 EasyTier 核心二进制：%s", s.coreBin)
		}
		if err != nil {
			s.setStopped(err.Error())
			if !s.waitIdle() {
				return
			}
			continue
		}

		s.ensureVersion()
		cmd := exec.Command(s.coreBin, s.coreArgs(cfgPath)...)
		cmd.Stdout = s.logs
		cmd.Stderr = s.logs
		if err := cmd.Start(); err != nil {
			s.setRestart("启动 easytier-core 失败：" + err.Error())
			if !s.sleep(backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		s.setRunning(cmd.Process.Pid)
		s.logf("easytier-core 已启动 (pid=%d)", cmd.Process.Pid)
		// net_up.sh waits for easytier0 itself and is a no-op without TUN.
		go s.runNetHook("up")
		syncCtx, stopSync := context.WithCancel(context.Background())
		go s.policySyncLoop(syncCtx)

		waitCh := make(chan error, 1)
		go func() { waitCh <- cmd.Wait() }()

		select {
		case werr := <-waitCh:
			stopSync()
			msg := exitMessage(werr)
			s.setRestart(msg)
			s.logf("easytier-core 已退出：%s", msg)
			s.runNetHook("down")
			if !s.sleep(backoff) {
				return
			}
			backoff = nextBackoff(backoff)
		case <-s.reloadCh:
			stopSync()
			s.terminate(cmd, waitCh)
			s.runNetHook("down")
			s.setStopped("")
			backoff = time.Second
		case <-s.stopCh:
			stopSync()
			s.terminate(cmd, waitCh)
			s.runNetHook("down")
			s.setStopped("")
			return
		}
	}
}

func (s *Supervisor) terminate(cmd *exec.Cmd, waitCh <-chan error) {
	if cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-waitCh:
		return
	case <-time.After(stopTimeout):
		_ = cmd.Process.Kill()
		select {
		case <-waitCh:
		case <-time.After(time.Second):
		}
	}
}

func exitMessage(err error) string {
	if err == nil {
		return "核心进程已退出（退出码 0）"
	}
	return "核心进程异常退出：" + err.Error()
}

func (s *Supervisor) ensureVersion() {
	s.verOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, s.coreBin, "--version").CombinedOutput()
		if err != nil {
			return
		}
		line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
		if line != "" {
			s.mu.Lock()
			s.version = line
			s.isMini = strings.Contains(strings.ToLower(line), "mini")
			s.mu.Unlock()
		}
	})
}

// netHookScript resolves pkg/scripts/net_up.sh or net_down.sh when the host
// exported RPKG_PKG_DIR (always set for rpkg plugins; skipped in local dev).
func (s *Supervisor) netHookScript(action string) string {
	pkg := strings.TrimSpace(os.Getenv("RPKG_PKG_DIR"))
	if pkg == "" {
		return ""
	}
	name := "net_down.sh"
	if action == "up" {
		name = "net_up.sh"
	}
	p := filepath.Join(pkg, "scripts", name)
	if !fileExists(p) {
		return ""
	}
	return p
}

// runNetHook applies the host net_up/net_down rules around each core start/stop.
// The host runs net_up once at plugin start, but easytier0 only appears after
// the core has been configured and started, so the supervisor re-runs the hooks
// here. Errors are logged, never fatal.
func (s *Supervisor) runNetHook(action string) {
	script := s.netHookScript(action)
	if script == "" {
		return
	}
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", script)
	cmd.Env = append(os.Environ(), "RPKG_RUNTIME_DIR="+s.runtimeDir)
	out, err := cmd.CombinedOutput()
	if trimmed := strings.TrimSpace(string(out)); trimmed != "" {
		s.logs.Write([]byte("net_" + action + ": " + trimmed + "\n"))
	}
	if err != nil {
		s.logf("net_%s hook failed: %v", action, err)
		return
	}
	s.logf("net_%s hook ok", action)
}

func (s *Supervisor) policySyncScript() string {
	pkg := strings.TrimSpace(os.Getenv("RPKG_PKG_DIR"))
	if pkg == "" {
		return ""
	}
	p := filepath.Join(pkg, "scripts", "policy_sync.sh")
	if !fileExists(p) {
		return ""
	}
	return p
}

// policySyncLoop mirrors the core's current TUN routes into the policy table
// used for LAN -> peer proxy CIDR traffic (see scripts/policy_sync.sh). Peer
// proxy routes appear/change after the core starts, so net_up's single run is
// not enough; re-sync every few seconds while this core instance is alive.
func (s *Supervisor) policySyncLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runPolicySync()
		}
	}
}

func (s *Supervisor) runPolicySync() {
	script := s.policySyncScript()
	if script == "" {
		return
	}
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", script)
	cmd.Env = append(os.Environ(), "RPKG_RUNTIME_DIR="+s.runtimeDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		s.logf("policy_sync failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
}

// coreArgs adapts command-line flags to the bundled binary flavour.
// easytier-mini only accepts -c/--config (read-only RPC on 127.0.0.1:15888 is fixed),
// while the full easytier-core accepts logging and RPC portal overrides.
func (s *Supervisor) coreArgs(cfgPath string) []string {
	s.mu.Lock()
	mini := s.isMini
	s.mu.Unlock()
	if mini {
		return []string{"-c", cfgPath}
	}
	return []string{"-c", cfgPath, "--console-log-level", "info", "--rpc-portal", rpcPortalAddr}
}

// prepareConfig renders easytier.toml and net.env into RPKG_RUNTIME_DIR.
func (s *Supervisor) prepareConfig() (string, error) {
	cfg := s.store.Get()
	if err := validateSettings(cfg); err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.runtimeDir, 0700); err != nil {
		return "", err
	}
	cfgPath := filepath.Join(s.runtimeDir, "easytier.toml")
	if err := writeFileAtomic(cfgPath, []byte(RenderTOML(cfg)), 0600); err != nil {
		return "", err
	}
	envPath := filepath.Join(s.runtimeDir, "net.env")
	_ = writeFileAtomic(envPath, []byte(RenderNetEnv(cfg, s.store.LANCIDR())), 0600)
	return cfgPath, nil
}
