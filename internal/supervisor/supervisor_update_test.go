//go:build windows

package supervisor

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"t3tray/internal/updatebusy"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type fakeJob struct {
	mu         sync.Mutex
	active     int
	owns       bool
	delay      time.Duration
	wait       <-chan struct{}
	entered    chan struct{}
	once       sync.Once
	drains     int
	ok         bool
	err        error
	closed     bool
	generation int
}

func (f *fakeJob) TerminateAndWait(time.Duration) (bool, error) {
	if f.entered != nil {
		f.once.Do(func() { close(f.entered) })
	}
	if f.wait != nil {
		<-f.wait
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drains++
	if f.ok {
		f.active = 0
	}
	if f.err != nil {
		return false, f.err
	}
	return f.ok, nil
}

func (f *fakeJob) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

func (f *fakeJob) OwnsPID(pid int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.owns && !f.closed && pid > 0
}

func (f *fakeJob) done() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.drains > 0
}

func (f *fakeJob) activeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active
}

func (f *fakeJob) drainCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.drains
}

func TestLoop_UpdateStopSkipsForeignAndRestarts(t *testing.T) {
	home := t.TempDir()
	cmd, exe := writeDesktopCmd(t, home)
	base := time.UnixMilli(1_700_000_000_000)
	writeInProgress(t, home, base, base.Add(60*time.Second))

	var buf lockedBuf
	now := base
	var serving bool
	var starts int
	var earlyForeign bool
	var sleeps []time.Duration
	job := &fakeJob{ok: true, active: 1, owns: true}
	s := &Supervisor{stopCh: make(chan struct{}), logOut: &buf}
	s.bindUpdateDetector(&updatebusy.Detector{
		Now: func() time.Time { return now },
		Paths: updatebusy.Paths{
			UserProfile:  home,
			LocalAppData: t.TempDir(),
			T3Cmd:        cmd,
		},
		Stat: func(path string) (os.FileInfo, error) {
			if strings.HasSuffix(path, "desktop-update-in-progress") && !serving {
				return nil, os.ErrNotExist
			}
			return os.Stat(path)
		},
		List: func() ([]updatebusy.Proc, error) {
			if !serving {
				return nil, nil
			}
			return []updatebusy.Proc{desktopProc(exe, base)}, nil
		},
	})
	s.hooks = &loopHooks{
		cliPresent: func() bool { return true },
		start: func() bool {
			starts++
			serving = true
			s.mu.Lock()
			s.job = job
			s.rootPID = 7
			s.startedAt = now
			s.mu.Unlock()
			return true
		},
		foreignAfter: func() bool {
			if starts < 2 {
				earlyForeign = true
			}
			return true
		},
		processAlive: func(int) bool { return starts == 1 && !job.done() },
		now:          func() time.Time { return now },
		sleep: func(d time.Duration) bool {
			if starts >= 2 {
				return false
			}
			sleeps = append(sleeps, d)
			now = now.Add(d)
			return true
		},
	}

	s.loop()

	if earlyForeign {
		t.Fatal("foreignAfter was consulted before the post-update restart")
	}
	if starts != 2 {
		t.Fatalf("starts = %d, want 2", starts)
	}
	if now.Before(base.Add(5 * time.Second)) {
		t.Fatalf("restarted at %s, before the 5s quiet period", now.Sub(base))
	}
	for _, d := range sleeps {
		if d != updatebusy.PollWhileBusy {
			t.Fatalf("sleeps = %v, want only %v polls and no backoff", sleeps, updatebusy.PollWhileBusy)
		}
	}
	log := buf.String()
	if strings.Count(log, "stopping serve: T3 Code update started") != 1 {
		t.Fatalf("update stop log count wrong:\n%s", log)
	}
}

func TestLoop_UpdateWindowStartsWhileMarkerValid(t *testing.T) {
	home := t.TempDir()
	cmd, exe := writeDesktopCmd(t, home)
	base := time.UnixMilli(1_700_000_000_000)
	writeInProgress(t, home, base, base.Add(60*time.Second))
	startedAt := runWindowLoop(t, home, cmd, base, func(now time.Time) []updatebusy.Proc {
		return []updatebusy.Proc{desktopProc(exe, base)}
	})
	if startedAt.Before(base.Add(5*time.Second)) || !startedAt.Before(base.Add(60*time.Second)) {
		t.Fatalf("started at %s, want the first quiet poll while the marker is still valid", startedAt.Sub(base))
	}
}

func TestLoop_UpdateWindowWaitsForInstallerAfterExpiry(t *testing.T) {
	home := t.TempDir()
	cmd, exe := writeDesktopCmd(t, home)
	local := t.TempDir()
	base := time.UnixMilli(1_700_000_000_000)
	writeInProgress(t, home, base, base.Add(60*time.Second))
	installer := updatebusy.Proc{
		Name:    "installer.exe",
		ExePath: filepath.Join(local, "t3code-updater", "installer.exe"),
	}
	var buf lockedBuf
	startedAt := runWindowLoop(t, home, cmd, base, func(now time.Time) []updatebusy.Proc {
		var procs []updatebusy.Proc
		if !now.Before(base.Add(10 * time.Second)) {
			procs = append(procs, desktopProc(exe, base.Add(10*time.Second)))
		}
		if now.Before(base.Add(65 * time.Second)) {
			procs = append(procs, installer)
		}
		return procs
	}, withLocal(local), withLog(&buf))
	if !startedAt.Equal(base.Add(70 * time.Second)) {
		t.Fatalf("started at %s, want 70s (after marker expiry and installer quiet)", startedAt.Sub(base))
	}
	if !strings.Contains(buf.String(), "installer.exe") {
		t.Fatalf("pause log missing installer name:\n%s", buf.String())
	}
}

func TestLoop_FreshMarkerDoesNotStopRestartedServer(t *testing.T) {
	home := t.TempDir()
	cmd, exe := writeDesktopCmd(t, home)
	base := time.UnixMilli(1_700_000_000_000)
	writeInProgress(t, home, base, base.Add(60*time.Second))
	showMain := false
	var buf lockedBuf
	startedAt := runWindowLoop(t, home, cmd, base, func(now time.Time) []updatebusy.Proc {
		if !showMain {
			return nil
		}
		return []updatebusy.Proc{desktopProc(exe, base)}
	}, withLog(&buf), withSleep(func(now time.Time) {
		if !now.Before(base.Add(4 * time.Second)) {
			showMain = true
		}
	}))
	if !startedAt.Equal(base.Add(6 * time.Second)) {
		t.Fatalf("started at %s, want 6s", startedAt.Sub(base))
	}
	log := buf.String()
	if strings.Contains(log, "stopping serve: T3 Code update started") {
		t.Fatalf("fresh marker stopped the restarted server:\n%s", log)
	}
	if !strings.Contains(log, "stopping serve: exited") {
		t.Fatalf("waitRun did not take the natural-exit path:\n%s", log)
	}
}

func TestLoop_WindowCapClosesWithoutRelaunch(t *testing.T) {
	home := t.TempDir()
	base := time.UnixMilli(1_700_000_000_000)
	writeInProgress(t, home, base, base.Add(60*time.Second))
	var buf lockedBuf
	var early bool
	startedAt := runWindowLoop(t, home, "", base, func(time.Time) []updatebusy.Proc {
		return nil
	}, withLog(&buf), withOnStart(func(now time.Time) {
		if now.Before(base.Add(10 * time.Minute)) {
			early = true
		}
	}))
	if early || startedAt.Before(base.Add(10*time.Minute)) {
		t.Fatalf("started at %s, before the 10 min cap", startedAt.Sub(base))
	}
	if !strings.Contains(buf.String(), "update window closed: 10 min cap") {
		t.Fatalf("log missing cap line:\n%s", buf.String())
	}
}

func TestLoop_LogsSlowScanAndInstallerName(t *testing.T) {
	var buf lockedBuf
	now := time.UnixMilli(1_700_000_000_000)
	local := t.TempDir()
	s := &Supervisor{stopCh: make(chan struct{}), logOut: &buf}
	s.bindUpdateDetector(&updatebusy.Detector{
		Now:  func() time.Time { return now },
		Stat: func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
		Paths: updatebusy.Paths{
			LocalAppData: local,
			UserProfile:  t.TempDir(),
		},
		List: func() ([]updatebusy.Proc, error) {
			now = now.Add(3 * time.Second)
			return []updatebusy.Proc{{
				Name:    "installer.exe",
				ExePath: filepath.Join(local, "t3code-updater", "installer.exe"),
			}}, nil
		},
	})
	s.hooks = &loopHooks{
		cliPresent:   func() bool { return true },
		start:        func() bool { t.Fatal("started while installer is running"); return false },
		foreignAfter: func() bool { return false },
		now:          func() time.Time { return now },
		sleep:        func(time.Duration) bool { return false },
	}
	s.loop()
	log := buf.String()
	if !strings.Contains(log, "process scan took 3s") {
		t.Fatalf("log missing slow scan:\n%s", log)
	}
	if !strings.Contains(log, "pause restart: T3 Code updater/installer is running (installer.exe)") {
		t.Fatalf("log missing installer name:\n%s", log)
	}
}

func TestRestartOwned_DrainsWithoutForeign(t *testing.T) {
	dir := t.TempDir()
	cli := filepath.Join(dir, "t3.cmd")
	if err := os.WriteFile(cli, []byte("echo"), 0o644); err != nil {
		t.Fatal(err)
	}
	runtime := filepath.Join(dir, "server-runtime.json")
	if err := os.WriteFile(runtime, []byte(`{"pid":4242,"host":"127.0.0.1","port":9}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf lockedBuf
	var starts atomic.Int32
	var current atomic.Pointer[fakeJob]
	var earlyForeign atomic.Bool
	var sawRunning atomic.Bool
	var sawForeign atomic.Bool
	entered := make(chan struct{})
	running := make(chan struct{})
	restarted := make(chan struct{})
	loopDone := make(chan struct{})

	s := &Supervisor{
		stopCh:              make(chan struct{}),
		logOut:              &buf,
		cliPathOverride:     cli,
		runtimePathOverride: runtime,
		loopRunning:         true,
	}
	s.hooks = &loopHooks{
		cliPresent: func() bool { return true },
		updateBusy: func() (bool, string) { return false, "" },
		start: func() bool {
			n := starts.Add(1)
			fj := &fakeJob{ok: true, active: 1, owns: true, generation: int(n)}
			if n == 1 {
				fj.delay = 2 * time.Second
				fj.entered = entered
				current.Store(fj)
				s.mu.Lock()
				s.job = fj
				s.rootPID = 4242
				s.startedAt = time.Now()
				s.mu.Unlock()
				close(running)
				return true
			}
			current.Store(fj)
			s.mu.Lock()
			s.job = fj
			s.rootPID = 4242
			s.startedAt = time.Now()
			s.mu.Unlock()
			close(restarted)
			return true
		},
		foreignAfter: func() bool {
			if starts.Load() < 2 {
				earlyForeign.Store(true)
			}
			return false
		},
		processAlive: func(pid int) bool {
			if pid != 4242 {
				return false
			}
			j := current.Load()
			if j == nil || j.generation != 1 {
				return false
			}
			return !j.done()
		},
		now:   time.Now,
		sleep: func(time.Duration) bool { return false },
	}

	go func() {
		s.loop()
		close(loopDone)
	}()
	select {
	case <-running:
	case <-time.After(2 * time.Second):
		t.Fatal("loop did not start the server")
	}

	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			return
		}
		deadline := time.Now().Add(1500 * time.Millisecond)
		for time.Now().Before(deadline) {
			st, label := s.CurrentStatus()
			if st == StatusForeignOwner {
				sawForeign.Store(true)
			}
			if st == StatusRunning && label == "Running on 127.0.0.1:9" {
				sawRunning.Store(true)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()

	if !s.RestartOwned() {
		t.Fatal("RestartOwned returned false")
	}
	<-sampled
	select {
	case <-restarted:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not restart after the drain")
	}
	select {
	case <-loopDone:
	case <-time.After(3 * time.Second):
		t.Fatal("loop did not finish")
	}
	if sawForeign.Load() || earlyForeign.Load() {
		t.Fatal("foreign state reported during restart")
	}
	if !sawRunning.Load() {
		t.Fatal("CurrentStatus never reported the owned server during the drain")
	}
	log := buf.String()
	if strings.Contains(log, "start failed") {
		t.Fatalf("start failed:\n%s", log)
	}
	if strings.Contains(log, "detected foreign") {
		t.Fatalf("foreign log:\n%s", log)
	}
	if !strings.Contains(log, "stopping serve: restart") {
		t.Fatalf("log missing restart reason:\n%s", log)
	}
}

func TestStopOwned_WaitsForUpdateDrain(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	fj := &fakeJob{ok: true, active: 2, owns: true, wait: release, entered: entered}
	var buf lockedBuf
	s := &Supervisor{
		stopCh:  make(chan struct{}),
		logOut:  &buf,
		job:     fj,
		rootPID: 5,
	}
	go s.stopServer(stopUpdate)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("update drain did not start")
	}
	returned := make(chan struct{})
	go func() {
		s.StopOwned()
		close(returned)
	}()
	select {
	case <-returned:
		t.Fatal("StopOwned returned before the job was empty")
	case <-time.After(200 * time.Millisecond):
	}
	if fj.done() || fj.activeCount() == 0 {
		t.Fatal("job emptied before the update drain was released")
	}
	close(release)
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("StopOwned did not return after the drain")
	}
	if fj.activeCount() != 0 || !fj.done() {
		t.Fatalf("job not empty after StopOwned, active=%d", fj.activeCount())
	}
	s.mu.Lock()
	left := s.job
	s.mu.Unlock()
	if left != nil {
		t.Fatal("job still stored")
	}
	log := buf.String()
	if strings.Count(log, "stopping serve: T3 Code update started") != 1 {
		t.Fatalf("log = %s", log)
	}
}

func TestStopOwned_RacesStartOnce(t *testing.T) {
	dir := t.TempDir()
	s := &Supervisor{
		stopCh:              make(chan struct{}),
		runtimePathOverride: filepath.Join(dir, "missing-runtime.json"),
	}
	reached := make(chan struct{})
	fj := &fakeJob{ok: true, active: 4, owns: true}
	s.hooks = &loopHooks{
		newJob: func() (jobTree, error) { return fj, nil },
		spawn:  func(jobTree) (int, error) { return 99, nil },
		beforeStore: func() {
			close(reached)
			for !s.isStopped() {
				time.Sleep(time.Millisecond)
			}
		},
	}
	result := make(chan bool, 1)
	go func() { result <- s.startOnce() }()
	select {
	case <-reached:
	case <-time.After(2 * time.Second):
		t.Fatal("startOnce did not reach the store point")
	}
	done := make(chan struct{})
	go func() {
		s.StopOwned()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("StopOwned hung")
	}
	if <-result {
		t.Fatal("startOnce stored a job after Exit")
	}
	s.mu.Lock()
	left := s.job
	s.mu.Unlock()
	if left != nil {
		t.Fatal("job still stored after StopOwned")
	}
	if fj.drainCount() == 0 || fj.activeCount() != 0 {
		t.Fatalf("new tree not drained, drains=%d active=%d", fj.drainCount(), fj.activeCount())
	}
}

func TestStop_DrainTimeoutLogged(t *testing.T) {
	var buf lockedBuf
	fj := &fakeJob{active: 3, owns: true}
	s := &Supervisor{
		stopCh:  make(chan struct{}),
		logOut:  &buf,
		job:     fj,
		rootPID: 1,
	}
	s.stopServer(stopExited)
	s.mu.Lock()
	left := s.job
	s.mu.Unlock()
	if left != nil {
		t.Fatal("job still stored after a timed-out drain")
	}
	log := buf.String()
	if !strings.Contains(log, "stopping serve: exited") {
		t.Fatalf("log missing stop reason:\n%s", log)
	}
	if !strings.Contains(log, "drain timed out") {
		t.Fatalf("log missing drain timeout:\n%s", log)
	}
}

type loopOpt func(*loopOpts)

type loopOpts struct {
	local   string
	log     *lockedBuf
	onStart func(time.Time)
	onSleep func(time.Time)
}

func withLocal(dir string) loopOpt   { return func(o *loopOpts) { o.local = dir } }
func withLog(buf *lockedBuf) loopOpt { return func(o *loopOpts) { o.log = buf } }
func withOnStart(fn func(time.Time)) loopOpt {
	return func(o *loopOpts) { o.onStart = fn }
}
func withSleep(fn func(time.Time)) loopOpt { return func(o *loopOpts) { o.onSleep = fn } }

// runWindowLoop drives the supervisor loop against a real detector and returns
// the simulated time of the first start. The started server then exits naturally.
func runWindowLoop(t *testing.T, home, cmd string, base time.Time, list func(time.Time) []updatebusy.Proc, opts ...loopOpt) time.Time {
	t.Helper()
	var o loopOpts
	for _, opt := range opts {
		opt(&o)
	}
	if o.local == "" {
		o.local = t.TempDir()
	}
	log := o.log
	if log == nil {
		log = &lockedBuf{}
	}
	now := base
	var starts int
	var startedAt time.Time
	s := &Supervisor{stopCh: make(chan struct{}), logOut: log}
	s.bindUpdateDetector(&updatebusy.Detector{
		Now: func() time.Time { return now },
		Paths: updatebusy.Paths{
			UserProfile:  home,
			LocalAppData: o.local,
			T3Cmd:        cmd,
		},
		List: func() ([]updatebusy.Proc, error) { return list(now), nil },
	})
	s.hooks = &loopHooks{
		cliPresent: func() bool { return true },
		start: func() bool {
			starts++
			startedAt = now
			if o.onStart != nil {
				o.onStart(now)
			}
			s.mu.Lock()
			s.job = &fakeJob{ok: true, owns: true}
			s.rootPID = 7
			s.startedAt = now
			s.mu.Unlock()
			return true
		},
		foreignAfter: func() bool { return false },
		processAlive: func(int) bool { return false },
		now:          func() time.Time { return now },
		sleep: func(d time.Duration) bool {
			if starts > 0 {
				return false
			}
			now = now.Add(d)
			if o.onSleep != nil {
				o.onSleep(now)
			}
			return true
		},
	}
	s.loop()
	if starts != 1 {
		t.Fatalf("starts = %d, want 1\n%s", starts, log.String())
	}
	return startedAt
}

func writeInProgress(t *testing.T, home string, started, expires time.Time) {
	t.Helper()
	path := filepath.Join(home, ".t3", "runtime", "desktop-update-in-progress")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"startedAt":%d,"expiresAt":%d}`, started.UnixMilli(), expires.UnixMilli())
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeDesktopCmd(t *testing.T, home string) (cmdPath, exePath string) {
	t.Helper()
	exePath = filepath.Join(home, "T3 Code (Beta).exe")
	if err := os.WriteFile(exePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmdPath = filepath.Join(home, ".t3", "bin", "t3.cmd")
	if err := os.MkdirAll(filepath.Dir(cmdPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cmdPath, []byte("\""+exePath+"\" %*\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return cmdPath, exePath
}

func desktopProc(exe string, created time.Time) updatebusy.Proc {
	return updatebusy.Proc{
		PID:           4,
		Name:          filepath.Base(exe),
		ExePath:       exe,
		CmdLine:       `"` + exe + `" --updated`,
		CreateTime:    created,
		HasCreateTime: true,
	}
}
