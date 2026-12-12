//go:build windows

package supervisor

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"sync"
	"time"

	"t3tray/internal/backoff"
	"t3tray/internal/cmdquote"
	"t3tray/internal/logroll"
	"t3tray/internal/ownership"
	"t3tray/internal/paths"
	"t3tray/internal/updatebusy"
	"t3tray/internal/winutil"
)

type Status int

const (
	StatusStopped Status = iota
	StatusWaiting
	StatusRunning
	StatusCLIMissing
	StatusForeignOwner
	StatusUpdateBusy
)

const (
	stopUpdate   = "update"
	stopRestart  = "restart"
	stopExit     = "exit"
	stopExited   = "exited"
	drainTimeout = 5 * time.Second
	waitPoll     = 500 * time.Millisecond
)

// jobTree is the server process tree. TerminateAndWait does not close the handle.
type jobTree interface {
	TerminateAndWait(timeout time.Duration) (drained bool, err error)
	Close() error
	OwnsPID(pid int) bool
}

var _ jobTree = (*winutil.Job)(nil)

type Supervisor struct {
	// mu guards the fields below through foreignAtStart.
	// Never call IsOwnedPID or ownership.ClassifyFile while holding s.mu.
	// Go mutexes are not reentrant.
	mu sync.Mutex

	job            jobTree
	rootPID        int
	attempt        int
	startedAt      time.Time
	stopCh         chan struct{}
	stopped        bool
	stopping       chan struct{}
	starting       chan struct{}
	stopReason     string
	logWriter      *os.File
	supLog         *os.File
	logOut         io.Writer
	foreignAtStart bool
	loopRunning    bool
	updateReason   string

	update *updatebusy.Detector

	// Test path overrides. Empty uses the paths package.
	runtimePathOverride string
	cliPathOverride     string

	// Seams for tests; nil means the real implementation.
	hooks *loopHooks

	// freshEnv overrides the registry environment read in tests.
	freshEnv func(overlay map[string]string) ([]string, error)

	exitOnce sync.Once
}

// loopHooks replaces the process-touching steps of the restart loop in tests.
type loopHooks struct {
	cliPresent   func() bool
	updateBusy   func() (bool, string)
	start        func() bool
	wait         func()
	foreignAfter func() bool
	now          func() time.Time
	sleep        func(time.Duration) bool
	processAlive func(int) bool
	newJob       func() (jobTree, error)
	spawn        func(job jobTree) (pid int, err error)
	beforeStore  func()
}

func New() (*Supervisor, error) {
	if err := logroll.EnsureDir(paths.TrayDataDir()); err != nil {
		return nil, err
	}
	sl, err := logroll.OpenAppend(paths.SupervisorLog())
	if err != nil {
		return nil, err
	}
	s := &Supervisor{
		stopCh: make(chan struct{}),
		supLog: sl,
		logOut: sl,
	}
	s.bindUpdateDetector(updatebusy.NewDetector())
	return s, nil
}

func (s *Supervisor) bindUpdateDetector(d *updatebusy.Detector) {
	s.update = d
	if d != nil {
		d.Log = s.writeSup
	}
}

func (s *Supervisor) CloseLogs() {
	if s.supLog != nil {
		_ = s.supLog.Close()
	}
}

func (s *Supervisor) writeSup(msg string) {
	w := s.logOut
	if w == nil {
		w = s.supLog
	}
	if w == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "%s %s\n", time.Now().Format(time.RFC3339), msg)
}

// LogTrayStart records the tray process. The version is the main module
// version when the build set one. A development build omits it.
func (s *Supervisor) LogTrayStart() {
	info, _ := debug.ReadBuildInfo()
	exe, err := os.Executable()
	if err != nil {
		exe = "(unavailable)"
	}
	s.writeSup(formatTrayStart(os.Getpid(), exe, versionFromBuildInfo(info)))
}

// LogTrayExit records why the tray is leaving. The first call wins, so the
// Exit item and the systray onExit callback do not write two lines.
func (s *Supervisor) LogTrayExit(reason string) {
	s.exitOnce.Do(func() {
		s.writeSup(formatTrayExit(reason))
	})
}

func formatTrayStart(pid int, exe, version string) string {
	line := fmt.Sprintf("tray start pid=%d exe=%s", pid, exe)
	if version != "" {
		line += " version=" + version
	}
	return line
}

func formatTrayExit(reason string) string {
	return "tray exit (" + reason + ")"
}

func versionFromBuildInfo(info *debug.BuildInfo) string {
	if info == nil {
		return ""
	}
	v := info.Main.Version
	if v == "" || v == "(devel)" {
		return ""
	}
	return v
}

// IsOwnedPID reports whether pid belongs to the job this tray started.
// It holds s.mu for the whole query so a drain cannot close the handle mid-call.
// Never call IsOwnedPID or ownership.ClassifyFile while holding s.mu.
func (s *Supervisor) IsOwnedPID(pid int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job == nil {
		return false
	}
	return s.job.OwnsPID(pid)
}

func (s *Supervisor) CheckStartupOwnership() ownership.State {
	st, _, err := ownership.ClassifyFile(s.serverRuntimePath(), s.processAlive, s.IsOwnedPID)
	if err != nil {
		return ownership.Absent
	}
	if st == ownership.Foreign {
		s.setForeign(true)
		s.writeSup("foreign server at startup")
	}
	return st
}

func (s *Supervisor) StartLoop() {
	s.mu.Lock()
	if s.loopRunning || s.foreignAtStart || s.stopped {
		s.mu.Unlock()
		return
	}
	s.loopRunning = true
	s.mu.Unlock()
	go s.loop()
}

func (s *Supervisor) loop() {
	h := s.loopHooksOrDefault()
	for {
		if !s.sleepOrStop(0) {
			return
		}
		s.joinStop()
		if !h.cliPresent() {
			s.setUpdateReason("")
			s.writeSup("t3.cmd missing")
			if !h.sleep(2 * time.Second) {
				return
			}
			continue
		}
		if busy, reason := h.updateBusy(); busy {
			s.setUpdateReason(reason)
			s.writeSup("pause restart: " + reason)
			if !h.sleep(updatebusy.PollWhileBusy) {
				return
			}
			continue
		}
		s.setUpdateReason("")
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			return
		}
		s.attempt++
		attempt := s.attempt
		s.mu.Unlock()

		if !h.start() {
			delay := backoff.Delay(attempt)
			s.writeSup(fmt.Sprintf("start failed, backoff %v", delay))
			if !h.sleep(delay) {
				return
			}
			continue
		}

		h.wait()
		s.joinStop()

		s.mu.Lock()
		reason := s.stopReason
		s.stopReason = ""
		started := s.startedAt
		stopped := s.stopped
		if trayCaused(reason) {
			s.attempt = 0
			s.mu.Unlock()
			if stopped || reason == stopExit {
				return
			}
			continue
		}
		s.mu.Unlock()
		uptime := h.now().Sub(started)
		reset := backoff.ShouldResetUptime(uptime)
		if reset {
			s.mu.Lock()
			s.attempt = backoff.NextAttemptAfterReset() - 1
			s.mu.Unlock()
		}
		if h.foreignAfter() {
			s.setForeign(true)
			s.writeSup("detected foreign owner after exit")
			return
		}
		if !reset {
			// The server started but exited quickly; back off so a crash loop cannot spin.
			delay := backoff.Delay(attempt)
			s.writeSup(fmt.Sprintf("serve exited after %v, backoff %v", uptime.Round(time.Millisecond), delay))
			if !h.sleep(delay) {
				return
			}
		}
	}
}

func trayCaused(reason string) bool {
	switch reason {
	case stopUpdate, stopRestart, stopExit:
		return true
	default:
		return false
	}
}

func (s *Supervisor) loopHooksOrDefault() loopHooks {
	h := loopHooks{
		cliPresent: func() bool {
			_, err := os.Stat(s.t3CmdPath())
			return err == nil
		},
		updateBusy: func() (bool, string) {
			if s.update == nil {
				return false, ""
			}
			return s.update.Busy()
		},
		start: s.startOnce,
		wait:  s.waitRun,
		foreignAfter: func() bool {
			st, _, _ := ownership.ClassifyFile(s.serverRuntimePath(), s.processAlive, s.IsOwnedPID)
			return st == ownership.Foreign
		},
		now:   time.Now,
		sleep: s.sleepOrStop,
	}
	if t := s.hooks; t != nil {
		if t.cliPresent != nil {
			h.cliPresent = t.cliPresent
		}
		if t.updateBusy != nil {
			h.updateBusy = t.updateBusy
		}
		if t.start != nil {
			h.start = t.start
		}
		if t.wait != nil {
			h.wait = t.wait
		}
		if t.foreignAfter != nil {
			h.foreignAfter = t.foreignAfter
		}
		if t.now != nil {
			h.now = t.now
		}
		if t.sleep != nil {
			h.sleep = t.sleep
		}
		h.processAlive = t.processAlive
		h.newJob = t.newJob
		h.spawn = t.spawn
		h.beforeStore = t.beforeStore
	}
	return h
}

func (s *Supervisor) sleepOrStop(d time.Duration) bool {
	if d <= 0 {
		select {
		case <-s.stopCh:
			return false
		default:
			return true
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-s.stopCh:
		return false
	case <-t.C:
		return true
	}
}

func (s *Supervisor) startOnce() bool {
	if s.isForeign() {
		return false
	}
	s.joinStop()

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return false
	}
	startCh := make(chan struct{})
	s.starting = startCh
	s.mu.Unlock()

	stored := false
	defer func() {
		if stored {
			return
		}
		s.mu.Lock()
		if s.starting == startCh {
			s.starting = nil
			close(startCh)
		}
		s.mu.Unlock()
	}()

	// Never call IsOwnedPID or ownership.ClassifyFile while holding s.mu.
	st, _, _ := ownership.ClassifyFile(s.serverRuntimePath(), s.processAlive, s.IsOwnedPID)
	if st == ownership.Foreign {
		return false
	}

	job, pid, serveLog, ok := s.spawnServer()
	if !ok {
		return false
	}
	if s.hooks != nil && s.hooks.beforeStore != nil {
		s.hooks.beforeStore()
	}

	s.mu.Lock()
	abort := s.stopped || s.stopping != nil
	if !abort {
		s.job = job
		s.rootPID = pid
		s.startedAt = time.Now()
		if serveLog != nil {
			if s.logWriter != nil {
				_ = s.logWriter.Close()
			}
			s.logWriter = serveLog
		}
		s.starting = nil
		close(startCh)
		stored = true
		s.mu.Unlock()
		s.writeSup(fmt.Sprintf("started serve wrapper pid %d", pid))
		return true
	}
	s.mu.Unlock()
	s.abandonTree(job, serveLog)
	return false
}

// ServeEnvBlock loads a fresh user environment for t3 serve and t3 pair.
// On failure it logs the fallback line and returns nil so CreateProcess inherits.
// The log never includes variable names or values.
func (s *Supervisor) ServeEnvBlock() []uint16 {
	env, err := s.loadFreshEnv(winutil.TrayEnvOverlay())
	var block []uint16
	if err == nil {
		block, err = winutil.EnvironmentBlock(env)
	}
	if err != nil {
		s.writeSup(fmt.Sprintf("serve env: inherited (%s)", err.Error()))
		return nil
	}
	s.writeSup("serve env: fresh")
	return block
}

func (s *Supervisor) loadFreshEnv(overlay map[string]string) ([]string, error) {
	if s.freshEnv != nil {
		return s.freshEnv(overlay)
	}
	return winutil.FreshUserEnvironment(overlay)
}

func (s *Supervisor) spawnServer() (jobTree, int, *os.File, bool) {
	if s.hooks != nil && (s.hooks.newJob != nil || s.hooks.spawn != nil) {
		return s.spawnServerHook()
	}
	job, err := winutil.NewKillOnCloseJob()
	if err != nil {
		s.writeSup(fmt.Sprintf("job create: %v", err))
		return nil, 0, nil, false
	}
	serveLog, err := logroll.OpenAppend(paths.ServeLog())
	if err != nil {
		_ = job.Close()
		return nil, 0, nil, false
	}
	cmdArgs := cmdquote.WindowsCmdQuoted(s.t3CmdPath(), paths.ServeArgs)
	pid, proc, err := winutil.StartHiddenCmdWithJob(cmdArgs, paths.UserProfile(), s.ServeEnvBlock(), job, serveLog, serveLog)
	if err != nil {
		_ = serveLog.Close()
		_ = job.Close()
		s.writeSup(fmt.Sprintf("start serve: %v", err))
		return nil, 0, nil, false
	}
	winutil.CloseProcessHandle(uintptr(proc))
	return job, pid, serveLog, true
}

func (s *Supervisor) spawnServerHook() (jobTree, int, *os.File, bool) {
	if s.hooks.newJob == nil || s.hooks.spawn == nil {
		s.writeSup("start serve: incomplete spawn hook")
		return nil, 0, nil, false
	}
	job, err := s.hooks.newJob()
	if err != nil {
		s.writeSup(fmt.Sprintf("job create: %v", err))
		return nil, 0, nil, false
	}
	pid, err := s.hooks.spawn(job)
	if err != nil {
		_ = job.Close()
		s.writeSup(fmt.Sprintf("start serve: %v", err))
		return nil, 0, nil, false
	}
	return job, pid, nil, true
}

func (s *Supervisor) abandonTree(job jobTree, serveLog *os.File) {
	if job != nil {
		drained, err := job.TerminateAndWait(drainTimeout)
		if err != nil {
			s.writeSup(fmt.Sprintf("drain: %v", err))
		}
		if !drained {
			s.writeSup("drain timed out")
		}
		_ = job.Close()
	}
	if serveLog != nil {
		_ = serveLog.Close()
	}
}

func (s *Supervisor) waitRun() {
	for {
		if s.updateStarting() {
			s.stopServer(stopUpdate)
			return
		}
		s.mu.Lock()
		root := s.rootPID
		started := s.startedAt
		s.mu.Unlock()
		if root == 0 || !s.processAlive(root) {
			s.stopServer(stopExited)
			return
		}
		if time.Since(started) >= 60*time.Second {
			s.mu.Lock()
			s.attempt = 0
			s.mu.Unlock()
		}
		if !s.sleepOrStop(waitPoll) {
			s.joinStop()
			return
		}
	}
}

func (s *Supervisor) updateStarting() bool {
	if s.update == nil {
		return false
	}
	return s.update.UpdateStarting()
}

// stopServer drains the current job. A caller that finds a drain already
// running waits for it and leaves that drain's stopReason in place.
func (s *Supervisor) stopServer(reason string) {
	s.mu.Lock()
	if s.stopping != nil {
		ch := s.stopping
		s.mu.Unlock()
		<-ch
		return
	}
	job := s.job
	if job == nil {
		if s.stopReason == "" {
			s.stopReason = reason
		}
		s.mu.Unlock()
		return
	}
	ch := make(chan struct{})
	s.stopping = ch
	if s.stopReason == "" {
		s.stopReason = reason
	} else {
		reason = s.stopReason
	}
	s.mu.Unlock()

	s.writeSup(stopLogLine(reason))
	drained, err := job.TerminateAndWait(drainTimeout)
	if err != nil {
		s.writeSup(fmt.Sprintf("drain: %v", err))
	}
	if !drained {
		s.writeSup("drain timed out")
	}

	s.mu.Lock()
	if s.job == job {
		_ = job.Close()
		s.job = nil
		s.rootPID = 0
	}
	if s.logWriter != nil {
		_ = s.logWriter.Close()
		s.logWriter = nil
	}
	s.stopping = nil
	close(ch)
	s.mu.Unlock()
}

func stopLogLine(reason string) string {
	switch reason {
	case stopUpdate:
		return "stopping serve: T3 Code update started"
	default:
		return "stopping serve: " + reason
	}
}

func (s *Supervisor) joinStop() {
	for {
		s.mu.Lock()
		ch := s.stopping
		s.mu.Unlock()
		if ch == nil {
			return
		}
		<-ch
	}
}

func (s *Supervisor) StopOwned() {
	s.mu.Lock()
	first := !s.stopped
	s.stopped = true
	// A drain already in progress owns stopReason. Do not replace it with exit.
	if s.stopping == nil && s.starting == nil && s.stopReason == "" {
		s.stopReason = stopExit
	}
	s.mu.Unlock()
	if first {
		close(s.stopCh)
	}
	// Wait until an in-flight startOnce has either stored its job or drained it.
	for {
		s.mu.Lock()
		startCh := s.starting
		stopCh := s.stopping
		s.mu.Unlock()
		if startCh != nil {
			<-startCh
			continue
		}
		if stopCh != nil {
			<-stopCh
			continue
		}
		s.mu.Lock()
		idle := s.starting == nil && s.stopping == nil
		job := s.job
		s.mu.Unlock()
		if !idle {
			continue
		}
		if job != nil {
			s.stopServer(stopExit)
		}
		return
	}
}

func (s *Supervisor) RestartOwned() bool {
	// Never call IsOwnedPID or ownership.ClassifyFile while holding s.mu.
	st, _, _ := ownership.ClassifyFile(s.serverRuntimePath(), s.processAlive, s.IsOwnedPID)
	s.mu.Lock()
	root := s.rootPID
	s.mu.Unlock()
	owned := st == ownership.Owned || (root != 0 && s.processAlive(root))
	if !owned {
		s.mu.Lock()
		pending := s.job != nil || s.stopping != nil
		s.mu.Unlock()
		if !pending {
			return false
		}
	}
	s.joinStop()
	s.mu.Lock()
	hasJob := s.job != nil
	s.mu.Unlock()
	if hasJob {
		s.stopServer(stopRestart)
	} else {
		s.mu.Lock()
		if s.stopReason == "" {
			s.stopReason = stopRestart
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	s.attempt = 0
	s.mu.Unlock()
	return true
}

func (s *Supervisor) CurrentStatus() (Status, string) {
	if s.isForeign() {
		return StatusForeignOwner, "Another server owns this home"
	}
	if _, err := os.Stat(s.t3CmdPath()); err != nil {
		return StatusCLIMissing, "Open T3 Code once to install the t3 command"
	}
	rt, err := ownership.ReadRuntime(s.serverRuntimePath())
	if err == nil && rt.PID != nil && s.processAlive(*rt.PID) {
		if s.IsOwnedPID(*rt.PID) {
			host := rt.Host
			if host == "" {
				host = "127.0.0.1"
			}
			return StatusRunning, fmt.Sprintf("Running on %s:%d", host, rt.Port)
		}
		return StatusForeignOwner, "Another server owns this home"
	}
	s.mu.Lock()
	root := s.rootPID
	updateReason := s.updateReason
	looping := s.loopRunning && !s.stopped
	s.mu.Unlock()
	if root != 0 && s.processAlive(root) {
		return StatusWaiting, "Waiting"
	}
	if updateReason != "" {
		return StatusUpdateBusy, "Waiting for T3 Code update…"
	}
	if looping {
		return StatusWaiting, "Waiting"
	}
	return StatusStopped, "Stopped"
}

func (s *Supervisor) setUpdateReason(reason string) {
	s.mu.Lock()
	s.updateReason = reason
	s.mu.Unlock()
}

func (s *Supervisor) EnsureOwnedOrStart() {
	st, _, _ := ownership.ClassifyFile(s.serverRuntimePath(), s.processAlive, s.IsOwnedPID)
	if st != ownership.Foreign {
		// The desktop server that blocked startup can be gone after the attach flow closes it.
		s.setForeign(false)
	}
	if st == ownership.Owned || st == ownership.Foreign {
		return
	}
	s.StartLoop()
}

func (s *Supervisor) setForeign(v bool) {
	s.mu.Lock()
	s.foreignAtStart = v
	s.mu.Unlock()
}

func (s *Supervisor) isForeign() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.foreignAtStart
}

func (s *Supervisor) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

func (s *Supervisor) WaitForLoopback(timeout time.Duration) (*ownership.Runtime, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rt, err := ownership.ReadRuntime(s.serverRuntimePath())
		if err == nil && rt.PID != nil && s.processAlive(*rt.PID) && rt.Host == "127.0.0.1" && s.IsOwnedPID(*rt.PID) {
			return rt, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return nil, fmt.Errorf("timeout waiting for server on 127.0.0.1")
}

func (s *Supervisor) ForeignBlocked() bool {
	return s.foreignAtStart
}

func (s *Supervisor) processAlive(pid int) bool {
	if s.hooks != nil && s.hooks.processAlive != nil {
		return s.hooks.processAlive(pid)
	}
	return winutil.ProcessAlive(pid)
}

func (s *Supervisor) serverRuntimePath() string {
	if s.runtimePathOverride != "" {
		return s.runtimePathOverride
	}
	return paths.ServerRuntimeJSON()
}

func (s *Supervisor) t3CmdPath() string {
	if s.cliPathOverride != "" {
		return s.cliPathOverride
	}
	return paths.T3Cmd()
}
