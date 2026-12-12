package updatebusy

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"t3tray/internal/t3cmdparse"
)

const (
	// PollWhileBusy is the sleep used by the supervisor while an update blocks a restart.
	PollWhileBusy = 2 * time.Second

	// A valid in-progress marker spans at most this long.
	inProgressMaxSpan = 5 * time.Minute
	// updateWindowCap closes an open window this long after the marker's startedAt.
	updateWindowCap = 10 * time.Minute
	// installerQuiet is how long the window stays open after the last installer sighting.
	// The quiet period starts no earlier than the moment the window opened.
	installerQuiet = 5 * time.Second
	// restartMarkerGrace applies only when the in-progress file is absent.
	restartMarkerGrace = 60 * time.Second
	// updatedCreateGrace applies only when the in-progress file is absent,
	// and only to a main process created less than this long ago.
	updatedCreateGrace = 30 * time.Second
	slowScanLog        = 2 * time.Second
)

// Proc is a process snapshot used by detection (testable without live Windows APIs).
type Proc struct {
	PID     int32
	Name    string
	ExePath string
	CmdLine string
	// CreateTime is the process creation time. HasCreateTime reports whether
	// CreateTime was supplied by the snapshot. A zero CreateTime with
	// HasCreateTime false means unknown; the detector may query CreateTime
	// for a process whose exe matches the desktop exe.
	CreateTime    time.Time
	HasCreateTime bool
}

// Paths supplies filesystem locations. Empty fields fall back to env-based defaults.
type Paths struct {
	LocalAppData string
	UserProfile  string
	T3Cmd        string
}

// Detector decides whether the tray should delay restarting t3 serve.
type Detector struct {
	Now        func() time.Time
	Stat       func(string) (os.FileInfo, error)
	ReadFile   func(string) ([]byte, error)
	List       func() ([]Proc, error)
	CreateTime func(pid int32) (time.Time, bool)
	// Log receives supervisor.log lines for a slow process scan and the window cap.
	Log   func(string)
	Paths Paths

	hasHandled bool
	handledMS  int64

	windowOpen      bool
	windowStartedMS int64
	windowOpened    time.Time
	mainSeen        bool
	lastInstaller   time.Time
	capLogged       bool

	restartSeen       bool
	lastRestartMtime  time.Time
	restartPauseUntil time.Time
}

// Busy reports whether serve restarts should wait, with a short reason for logs.
// Order: missing t3.cmd target, an unhandled valid in-progress marker (opens the
// window), the update window, a running installer, then the restart-marker and
// fresh --updated fallbacks (those two only when the in-progress file is absent).
func (d *Detector) Busy() (bool, string) {
	if d == nil {
		return false, ""
	}
	now := d.now()
	if reason := d.cliTargetMissing(); reason != "" {
		return true, reason
	}
	var snap procSnap
	if started, ok := d.unhandledValid(now); ok {
		d.openWindow(started, now)
	}
	if d.windowOpen {
		if busy, reason := d.pollWindow(now, &snap); busy {
			return true, reason
		}
	}
	if reason := d.installerReason(d.procs(&snap)); reason != "" {
		return true, reason
	}
	if d.inProgressAbsent() {
		// A scan above may have moved the clock. Read it again before storing
		// the restart-marker pause or judging --updated process age.
		now = d.now()
		if reason := d.restartMarkerBusy(now); reason != "" {
			return true, reason
		}
		if reason := d.updatedFallback(d.procs(&snap), now); reason != "" {
			return true, reason
		}
	}
	return false, ""
}

// UpdateStarting reports a valid in-progress marker whose startedAt this
// detector has not handled. It opens the update window and records that
// startedAt. It does not scan processes. The same startedAt returns false
// after the first call so a restarted server is not stopped again.
func (d *Detector) UpdateStarting() bool {
	if d == nil {
		return false
	}
	now := d.now()
	started, ok := d.unhandledValid(now)
	if !ok {
		return false
	}
	d.openWindow(started, now)
	return true
}

func (d *Detector) openWindow(startedMS int64, now time.Time) {
	d.hasHandled = true
	d.handledMS = startedMS
	d.windowOpen = true
	d.windowStartedMS = startedMS
	d.windowOpened = now
	d.mainSeen = false
	d.lastInstaller = time.Time{}
	d.capLogged = false
}

func (d *Detector) pollWindow(now time.Time, snap *procSnap) (bool, string) {
	if now.UnixMilli() >= d.windowStartedMS+updateWindowCap.Milliseconds() {
		d.windowOpen = false
		if !d.capLogged {
			d.capLogged = true
			d.log("update window closed: 10 min cap")
		}
		return false, ""
	}
	procs := d.procs(snap)
	// List can take seconds. The installer sighting is the clock after it
	// returns, so the 5s quiet period starts at that observation.
	seen := d.now()
	desktop := d.desktopExe()
	installer := ""
	for _, p := range procs {
		if name, ok := installerDisplay(p, d.localAppData()); ok {
			d.lastInstaller = seen
			if installer == "" {
				installer = name
			}
		}
		if !exeMatches(p, desktop) || cmdlineExcluded(p.CmdLine) {
			continue
		}
		ct, ok := d.lookupCreateTime(p)
		if !ok {
			continue
		}
		if ct.UnixMilli() >= d.windowStartedMS {
			d.mainSeen = true
		}
	}
	if d.mainSeen && d.installerQuiet(seen) {
		d.windowOpen = false
		return false, ""
	}
	if installer != "" {
		return true, "T3 Code update in progress (" + installer + ")"
	}
	return true, "T3 Code update in progress"
}

func (d *Detector) installerQuiet(now time.Time) bool {
	since := d.windowOpened
	if !d.lastInstaller.IsZero() && d.lastInstaller.After(since) {
		since = d.lastInstaller
	}
	return !now.Before(since.Add(installerQuiet))
}

type procSnap struct {
	done  bool
	procs []Proc
}

func (d *Detector) procs(snap *procSnap) []Proc {
	if snap.done {
		return snap.procs
	}
	snap.done = true
	snap.procs = d.scan()
	return snap.procs
}

// procReader is the process snapshot surface.
// list reads pids, names, exe paths, and command lines. It does not call
// CreateTime. creation reads CreateTime for one pid.
type procReader struct {
	Pids       func() ([]int32, error)
	Name       func(pid int32) (string, error)
	Exe        func(pid int32) (string, error)
	Cmdline    func(pid int32) (string, error)
	CreateTime func(pid int32) (int64, error)
}

func (r procReader) list() ([]Proc, error) {
	if r.Pids == nil {
		return nil, nil
	}
	pids, err := r.Pids()
	if err != nil {
		return nil, err
	}
	out := make([]Proc, 0, len(pids))
	for _, pid := range pids {
		item := Proc{PID: pid}
		if r.Name != nil {
			if name, err := r.Name(pid); err == nil {
				item.Name = name
			}
		}
		if r.Exe != nil {
			if exe, err := r.Exe(pid); err == nil {
				item.ExePath = exe
			}
		}
		if r.Cmdline != nil {
			if cmd, err := r.Cmdline(pid); err == nil {
				item.CmdLine = cmd
			}
		}
		if item.Name == "" && item.ExePath == "" && item.CmdLine == "" {
			continue
		}
		if strings.TrimSpace(item.Name) == "" && strings.TrimSpace(item.ExePath) == "" {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

func (r procReader) creation(pid int32) (time.Time, bool) {
	if pid <= 0 || r.CreateTime == nil {
		return time.Time{}, false
	}
	ms, err := r.CreateTime(pid)
	if err != nil || ms <= 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(ms), true
}

func (d *Detector) scan() []Proc {
	if d.List == nil {
		return nil
	}
	start := d.now()
	procs, err := d.List()
	elapsed := d.now().Sub(start)
	if elapsed > slowScanLog {
		d.log(fmt.Sprintf("process scan took %s", elapsed))
	}
	if err != nil {
		return nil
	}
	return procs
}

func (d *Detector) log(msg string) {
	if d.Log != nil && msg != "" {
		d.Log(msg)
	}
}

func (d *Detector) unhandledValid(now time.Time) (int64, bool) {
	started, expires, ok := d.readMarkerSpan()
	if !ok || !markerValid(started, expires, now) {
		return 0, false
	}
	if d.hasHandled && d.handledMS == started {
		return 0, false
	}
	return started, true
}

func (d *Detector) readMarkerSpan() (int64, int64, bool) {
	path := d.inProgressPath()
	if _, err := d.stat(path); err != nil {
		return 0, 0, false
	}
	data, err := d.readFile(path)
	if err != nil {
		return 0, 0, false
	}
	return parseMarker(data)
}

func (d *Detector) inProgressAbsent() bool {
	_, err := d.stat(d.inProgressPath())
	return os.IsNotExist(err)
}

type markerFile struct {
	StartedAt *float64 `json:"startedAt"`
	ExpiresAt *float64 `json:"expiresAt"`
}

func parseMarker(data []byte) (int64, int64, bool) {
	var m markerFile
	if err := json.Unmarshal(data, &m); err != nil {
		return 0, 0, false
	}
	if m.StartedAt == nil || m.ExpiresAt == nil {
		return 0, 0, false
	}
	started, ok1 := finiteMillis(*m.StartedAt)
	expires, ok2 := finiteMillis(*m.ExpiresAt)
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	return started, expires, true
}

func finiteMillis(v float64) (int64, bool) {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > float64(math.MaxInt64) {
		return 0, false
	}
	return int64(v), true
}

func markerValid(started, expires int64, now time.Time) bool {
	if expires <= started {
		return false
	}
	if expires-started > inProgressMaxSpan.Milliseconds() {
		return false
	}
	n := now.UnixMilli()
	return started <= n && n < expires
}

func (d *Detector) restartMarkerBusy(now time.Time) string {
	info, err := d.stat(d.restartMarkerPath())
	if err != nil {
		return ""
	}
	mt := info.ModTime()
	if !d.restartSeen {
		d.restartSeen = true
		d.lastRestartMtime = mt
		age := now.Sub(mt)
		if age >= 0 && age < restartMarkerGrace {
			d.restartPauseUntil = now.Add(restartMarkerGrace - age)
			return "T3 Code update marker is recent"
		}
		return ""
	}
	if mt.After(d.lastRestartMtime) {
		d.lastRestartMtime = mt
		until := mt.Add(restartMarkerGrace)
		if until.After(d.restartPauseUntil) {
			d.restartPauseUntil = until
		}
		return "T3 Code update marker changed"
	}
	if !d.restartPauseUntil.IsZero() && now.Before(d.restartPauseUntil) {
		return "waiting for T3 Code update to settle"
	}
	return ""
}

func (d *Detector) updatedFallback(procs []Proc, now time.Time) string {
	desktop := d.desktopExe()
	for _, p := range procs {
		if !exeMatches(p, desktop) || cmdlineExcluded(p.CmdLine) {
			continue
		}
		if !strings.Contains(strings.ToLower(p.CmdLine), "--updated") {
			continue
		}
		ct, ok := d.lookupCreateTime(p)
		if !ok || ct.After(now) {
			continue
		}
		if now.Sub(ct) < updatedCreateGrace {
			return "T3 Code is relaunching after an update"
		}
	}
	return ""
}

func (d *Detector) installerReason(procs []Proc) string {
	for _, p := range procs {
		display, kind, ok := installerMatch(p, d.localAppData())
		if !ok {
			continue
		}
		if kind == installerSetup {
			return "T3 Code installer is running (" + display + ")"
		}
		return "T3 Code updater/installer is running (" + display + ")"
	}
	return ""
}

const (
	installerUpdater = "updater"
	installerSetup   = "setup"
)

func installerDisplay(p Proc, local string) (string, bool) {
	display, _, ok := installerMatch(p, local)
	return display, ok
}

func installerMatch(p Proc, local string) (display, kind string, ok bool) {
	name := strings.ToLower(filepath.Base(p.Name))
	if name == "" {
		name = strings.ToLower(filepath.Base(p.ExePath))
	}
	display = p.Name
	if display == "" {
		display = filepath.Base(p.ExePath)
	}
	path := strings.ToLower(filepath.Clean(p.ExePath))
	cmd := strings.ToLower(p.CmdLine)
	localClean := strings.ToLower(filepath.Clean(local))
	caches := updaterCacheDirs()
	if isUpdaterInstallerName(name) && (pathUnderUpdaterCache(path, localClean, caches) || pathUnderUpdaterCache(cmd, localClean, caches)) {
		return display, installerUpdater, true
	}
	if strings.HasPrefix(name, "t3-code-") && strings.HasSuffix(name, ".exe") {
		return display, installerSetup, true
	}
	return "", "", false
}

// lookupCreateTime uses a snapshot time when the caller set one.
// Otherwise it queries CreateTime, and only the caller does that after the
// exe path has matched the desktop exe.
func (d *Detector) lookupCreateTime(p Proc) (time.Time, bool) {
	if p.HasCreateTime {
		if p.CreateTime.IsZero() {
			return time.Time{}, false
		}
		return p.CreateTime, true
	}
	if d.CreateTime == nil || p.PID <= 0 {
		return time.Time{}, false
	}
	return d.CreateTime(p.PID)
}

func exeMatches(p Proc, desktopExe string) bool {
	if desktopExe == "" || p.ExePath == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(p.ExePath), filepath.Clean(desktopExe))
}

func cmdlineExcluded(cmd string) bool {
	c := strings.ToLower(cmd)
	return strings.Contains(c, ".asar") || strings.Contains(c, "--type=")
}

func (d *Detector) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Detector) stat(path string) (os.FileInfo, error) {
	if d.Stat != nil {
		return d.Stat(path)
	}
	return os.Stat(path)
}

func (d *Detector) readFile(path string) ([]byte, error) {
	if d.ReadFile != nil {
		return d.ReadFile(path)
	}
	return os.ReadFile(path)
}

func (d *Detector) localAppData() string {
	if d.Paths.LocalAppData != "" {
		return d.Paths.LocalAppData
	}
	return os.Getenv("LOCALAPPDATA")
}

func (d *Detector) userProfile() string {
	if d.Paths.UserProfile != "" {
		return d.Paths.UserProfile
	}
	return os.Getenv("USERPROFILE")
}

func (d *Detector) t3CmdPath() string {
	if d.Paths.T3Cmd != "" {
		return d.Paths.T3Cmd
	}
	return filepath.Join(d.userProfile(), ".t3", "bin", "t3.cmd")
}

func (d *Detector) inProgressPath() string {
	return filepath.Join(d.userProfile(), ".t3", "runtime", "desktop-update-in-progress")
}

func (d *Detector) restartMarkerPath() string {
	return filepath.Join(d.userProfile(), ".t3", "runtime", "desktop-update-restart")
}

func (d *Detector) desktopExe() string {
	exe, err := t3cmdparse.DesktopExeFromCmd(d.t3CmdPath())
	if err != nil {
		return ""
	}
	return exe
}

func updaterCacheDirs() []string {
	return []string{"t3code-updater", "t3-code-desktop-updater"}
}

func (d *Detector) cliTargetMissing() string {
	cmdPath := d.t3CmdPath()
	if _, err := d.stat(cmdPath); err != nil {
		return ""
	}
	exe, err := t3cmdparse.DesktopExeFromCmd(cmdPath)
	if err != nil || exe == "" {
		return ""
	}
	if _, err := d.stat(exe); err != nil {
		return "t3.cmd target missing; open T3 Code once"
	}
	return ""
}

func isUpdaterInstallerName(name string) bool {
	return name == "installer.exe" || strings.HasPrefix(name, "t3-code-")
}

func pathUnderUpdaterCache(path, localAppData string, caches []string) bool {
	if path == "" || localAppData == "" {
		return false
	}
	for _, cache := range caches {
		root := strings.ToLower(filepath.Clean(filepath.Join(localAppData, cache)))
		if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
			return true
		}
		// Command lines may use mixed separators.
		if strings.Contains(path, strings.ToLower(cache)) {
			return true
		}
	}
	return false
}
