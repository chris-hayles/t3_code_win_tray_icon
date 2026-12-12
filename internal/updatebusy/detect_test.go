package updatebusy

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBusy_InstallerUnderUpdaterCache(t *testing.T) {
	local := t.TempDir()
	d := &Detector{
		Now: func() time.Time { return time.Unix(1_700_000_000, 0) },
		Paths: Paths{
			LocalAppData: local,
			UserProfile:  t.TempDir(),
		},
		List: func() ([]Proc, error) {
			return []Proc{{
				Name:    "installer.exe",
				ExePath: filepath.Join(local, "t3code-updater", "installer.exe"),
			}}, nil
		},
		Stat: func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
	}
	busy, reason := d.Busy()
	if !busy {
		t.Fatal("expected busy while updater installer runs")
	}
	if !strings.Contains(reason, "installer.exe") {
		t.Fatalf("reason %q does not name the installer process", reason)
	}
}

func TestBusy_T3CodeSetupExeName(t *testing.T) {
	d := &Detector{
		Now:   func() time.Time { return time.Unix(1_700_000_000, 0) },
		Paths: Paths{LocalAppData: t.TempDir(), UserProfile: t.TempDir()},
		List: func() ([]Proc, error) {
			return []Proc{{Name: "T3-Code-0.1.7-x64.exe", ExePath: `C:\Temp\T3-Code-0.1.7-x64.exe`}}, nil
		},
		Stat: func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
	}
	busy, reason := d.Busy()
	if !busy {
		t.Fatal("expected busy for T3-Code setup process")
	}
	if !strings.Contains(reason, "T3-Code-0.1.7-x64.exe") {
		t.Fatalf("reason %q does not name the setup process", reason)
	}
}

func TestBusy_IgnoresStalePendingFilesAlone(t *testing.T) {
	// pending\ leftovers after a finished update must not block by themselves.
	local := t.TempDir()
	_ = os.MkdirAll(filepath.Join(local, "t3code-updater", "pending"), 0o755)
	_ = os.WriteFile(filepath.Join(local, "t3code-updater", "pending", "T3-Code-0.1.7-x64.exe"), []byte("x"), 0o644)
	d := &Detector{
		Now:   func() time.Time { return time.Unix(1_700_000_000, 0) },
		Paths: Paths{LocalAppData: local, UserProfile: t.TempDir()},
		List:  func() ([]Proc, error) { return nil, nil },
		Stat:  func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
	}
	busy, _ := d.Busy()
	if busy {
		t.Fatal("pending installer files alone must not mark busy")
	}
}

func TestBusy_MarkerChangeThenSettle(t *testing.T) {
	home := t.TempDir()
	marker := filepath.Join(home, ".t3", "runtime", "desktop-update-restart")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	stale := time.Unix(1_700_000_000, 0).Add(-24 * time.Hour)
	if err := os.Chtimes(marker, stale, stale); err != nil {
		t.Fatal(err)
	}

	now := time.Unix(1_700_000_000, 0)
	d := &Detector{
		Now:   func() time.Time { return now },
		Paths: Paths{LocalAppData: t.TempDir(), UserProfile: home},
		List:  func() ([]Proc, error) { return nil, nil },
	}

	busy, _ := d.Busy()
	if busy {
		t.Fatal("stale marker on first observation must not block")
	}

	fresh := now.Add(-10 * time.Second)
	if err := os.Chtimes(marker, fresh, fresh); err != nil {
		t.Fatal(err)
	}
	busy, reason := d.Busy()
	if !busy {
		t.Fatalf("expected busy after marker change, reason=%q", reason)
	}

	// Still inside the 60s grace measured from the marker mtime (now-10s + 60s).
	now = now.Add(40 * time.Second)
	busy, _ = d.Busy()
	if !busy {
		t.Fatal("expected to stay busy inside the 60s restart-marker grace")
	}

	now = now.Add(11 * time.Second)
	busy, _ = d.Busy()
	if busy {
		t.Fatal("expected clear after 60s from the restart-marker mtime")
	}
}

func TestBusy_MissingDesktopTarget(t *testing.T) {
	home := t.TempDir()
	cmd := filepath.Join(home, ".t3", "bin", "t3.cmd")
	if err := os.MkdirAll(filepath.Dir(cmd), 0o755); err != nil {
		t.Fatal(err)
	}
	missingExe := filepath.Join(home, "T3 Code (Nightly).exe")
	body := "@echo off\r\nif exist \"" + missingExe + "\" goto run\r\nexit /b 127\r\n:run\r\n\"" + missingExe + "\" server.asar %*\r\n"
	if err := os.WriteFile(cmd, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	d := &Detector{
		Now:   func() time.Time { return time.Unix(1_700_000_000, 0) },
		Paths: Paths{LocalAppData: t.TempDir(), UserProfile: home, T3Cmd: cmd},
		List:  func() ([]Proc, error) { return nil, nil },
	}
	busy, reason := d.Busy()
	if !busy {
		t.Fatal("expected busy when t3.cmd target exe is missing")
	}
	if reason == "" {
		t.Fatal("expected reason")
	}
}

func TestBusy_UpdatedRelaunchClearsWhileDesktopStaysAlive(t *testing.T) {
	home := t.TempDir()
	cmd, exe := writeDesktopCmd(t, home)
	base := time.UnixMilli(1_700_000_000_000)

	oldNow := base
	old := newFallbackDetector(home, cmd, &oldNow, mainProc(exe, 7, base.Add(-6*time.Minute)))
	if busy, reason := old.Busy(); busy {
		t.Fatalf("process created 6 min ago must not pause, reason=%q", reason)
	}

	now := base
	created := base.Add(-5 * time.Second)
	young := newFallbackDetector(home, cmd, &now, mainProc(exe, 8, created))
	busy, reason := young.Busy()
	if !busy {
		t.Fatal("expected pause for a main process created 5s ago")
	}
	if reason == "" {
		t.Fatal("expected reason")
	}

	now = created.Add(30*time.Second - time.Millisecond)
	busy, _ = young.Busy()
	if !busy {
		t.Fatal("expected pause until 30s after creation")
	}
	now = created.Add(30 * time.Second)
	busy, _ = young.Busy()
	if busy {
		t.Fatal("expected clear at 30s after creation while the process stays alive")
	}

	unknownNow := base
	unknown := newFallbackDetector(home, cmd, &unknownNow, Proc{
		PID:     9,
		Name:    filepath.Base(exe),
		ExePath: exe,
		CmdLine: `"` + exe + `" --updated`,
	})
	if busy, reason := unknown.Busy(); busy {
		t.Fatalf("unknown create time must not grant --updated grace, reason=%q", reason)
	}

	// An in-progress file, even a stale one, disables the --updated fallback.
	writeInProgress(t, home, base.Add(-2*time.Minute), base.Add(-time.Minute))
	heldNow := base
	held := newFallbackDetector(home, cmd, &heldNow, mainProc(exe, 10, base.Add(-5*time.Second)))
	if busy, reason := held.Busy(); busy {
		t.Fatalf("in-progress file present must not apply --updated grace, reason=%q", reason)
	}
}

func TestBusy_RestartMarkerIgnoredWhenInProgressExists(t *testing.T) {
	home := t.TempDir()
	base := time.UnixMilli(1_700_000_000_000)
	writeRestartMarker(t, home, base.Add(-10*time.Second))
	writeInProgress(t, home, base.Add(-2*time.Minute), base.Add(-time.Minute))
	now := base
	d := &Detector{
		Now:   func() time.Time { return now },
		Paths: Paths{LocalAppData: t.TempDir(), UserProfile: home},
		List:  func() ([]Proc, error) { return nil, nil },
	}
	if busy, reason := d.Busy(); busy {
		t.Fatalf("restart marker must not pause while an in-progress file exists, reason=%q", reason)
	}
}

func TestMarker_InvalidDoesNotOpenWindow(t *testing.T) {
	base := time.UnixMilli(1_700_000_000_000)
	cases := []struct {
		name string
		body string
	}{
		{"stale", fmt.Sprintf(`{"startedAt":%d,"expiresAt":%d}`, base.Add(-2*time.Minute).UnixMilli(), base.Add(-time.Second).UnixMilli())},
		{"malformed", `{"startedAt":"nope"}`},
		{"future", fmt.Sprintf(`{"startedAt":%d,"expiresAt":%d}`, base.Add(time.Minute).UnixMilli(), base.Add(2*time.Minute).UnixMilli())},
		{"overlong", fmt.Sprintf(`{"startedAt":%d,"expiresAt":%d}`, base.Add(-time.Second).UnixMilli(), base.Add(-time.Second).Add(5*time.Minute+time.Millisecond).UnixMilli())},
		{"nonfinite", `{"startedAt":1e309,"expiresAt":1e309}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, ".t3", "runtime", "desktop-update-in-progress")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			d := &Detector{
				Now:   func() time.Time { return base },
				Paths: Paths{UserProfile: home, LocalAppData: t.TempDir()},
				List:  func() ([]Proc, error) { return nil, nil },
			}
			if d.UpdateStarting() {
				t.Fatal("UpdateStarting true for invalid marker")
			}
			if busy, reason := d.Busy(); busy {
				t.Fatalf("Busy true for invalid marker, reason=%q", reason)
			}
		})
	}
}

func TestMarker_ExactFiveMinuteSpanOpensWindow(t *testing.T) {
	home := t.TempDir()
	base := time.UnixMilli(1_700_000_000_000)
	writeInProgress(t, home, base, base.Add(5*time.Minute))
	d := &Detector{
		Now:   func() time.Time { return base },
		Paths: Paths{UserProfile: home, LocalAppData: t.TempDir()},
		List:  func() ([]Proc, error) { return nil, nil },
	}
	if !d.UpdateStarting() {
		t.Fatal("expected a 5 minute span to open the window")
	}
	if d.UpdateStarting() {
		t.Fatal("same startedAt must not stop the server again")
	}
}

func TestWindow_QuietAndCapBoundaries(t *testing.T) {
	home := t.TempDir()
	cmd, exe := writeDesktopCmd(t, home)
	base := time.UnixMilli(1_700_000_000_000)
	writeInProgress(t, home, base, base.Add(60*time.Second))
	now := base
	procs := []Proc{mainProc(exe, 3, base)}
	var logs []string
	d := &Detector{
		Now:   func() time.Time { return now },
		Paths: Paths{UserProfile: home, LocalAppData: t.TempDir(), T3Cmd: cmd},
		List:  func() ([]Proc, error) { return procs, nil },
		Log:   func(msg string) { logs = append(logs, msg) },
	}
	if busy, _ := d.Busy(); !busy {
		t.Fatal("expected the window to open")
	}
	now = base.Add(5*time.Second - time.Millisecond)
	if busy, _ := d.Busy(); !busy {
		t.Fatal("expected to stay busy 1ms before installer quiet")
	}
	now = base.Add(5 * time.Second)
	if busy, reason := d.Busy(); busy {
		t.Fatalf("expected start once quiet elapsed while the marker is still valid, reason=%q", reason)
	}
	if d.UpdateStarting() {
		t.Fatal("handled marker must not stop the restarted server")
	}

	// Installer sightings push the quiet deadline, including after the marker expires.
	home2 := t.TempDir()
	cmd2, exe2 := writeDesktopCmd(t, home2)
	writeInProgress(t, home2, base, base.Add(60*time.Second))
	now = base
	var listed []Proc
	d2 := &Detector{
		Now:   func() time.Time { return now },
		Paths: Paths{UserProfile: home2, LocalAppData: t.TempDir(), T3Cmd: cmd2},
		List:  func() ([]Proc, error) { return listed, nil },
	}
	listed = []Proc{
		mainProc(exe2, 4, base),
		{Name: "installer.exe", ExePath: filepath.Join(d2.localAppData(), "t3code-updater", "installer.exe")},
	}
	if busy, _ := d2.Busy(); !busy {
		t.Fatal("expected busy at window open")
	}
	now = base.Add(4 * time.Second)
	busy, reason := d2.Busy()
	if !busy || !strings.Contains(reason, "installer.exe") {
		t.Fatalf("expected installer to keep the window open, busy=%v reason=%q", busy, reason)
	}
	now = base.Add(70 * time.Second)
	listed = []Proc{mainProc(exe2, 4, base)}
	// Last installer sighting was at +4s, so quiet ends at +9s. Marker expired at +60s.
	busy, reason = d2.Busy()
	if busy {
		t.Fatalf("expected clear after marker expiry once installer quiet elapsed, reason=%q", reason)
	}

	home3 := t.TempDir()
	writeInProgress(t, home3, base, base.Add(60*time.Second))
	now = base
	logs = nil
	d3 := &Detector{
		Now:   func() time.Time { return now },
		Paths: Paths{UserProfile: home3, LocalAppData: t.TempDir()},
		List:  func() ([]Proc, error) { return nil, nil },
		Log:   func(msg string) { logs = append(logs, msg) },
	}
	if busy, _ := d3.Busy(); !busy {
		t.Fatal("expected window open with no relaunch")
	}
	now = base.Add(10*time.Minute - time.Millisecond)
	if busy, _ := d3.Busy(); !busy {
		t.Fatal("expected window to stay open 1ms before the cap")
	}
	now = base.Add(10 * time.Minute)
	if busy, reason := d3.Busy(); busy {
		t.Fatalf("expected cap to close the window, reason=%q", reason)
	}
	if !contains(logs, "update window closed: 10 min cap") {
		t.Fatalf("logs = %v", logs)
	}
}

func TestMainProcessExclusionsAndCmdRewrite(t *testing.T) {
	home := t.TempDir()
	cmd, exe := writeDesktopCmd(t, home)
	base := time.UnixMilli(1_700_000_000_000)
	other := filepath.Join(home, "other.exe")
	if err := os.WriteFile(other, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []Proc{
		{ExePath: exe, CmdLine: `"` + exe + `" server.asar\apps\server\dist\bin.mjs`},
		{ExePath: exe, CmdLine: `"` + exe + `" app.asar\apps\desktop\dist-electron\snapShot\RegionWorker.cjs`},
		{ExePath: exe, CmdLine: `"` + exe + `" app.asar\node_modules\playwright-core\cli.js run-driver`},
		{ExePath: exe, CmdLine: `"` + exe + `" --type=utility`},
		{ExePath: other, CmdLine: `"` + other + `"`},
	}
	for _, bad := range cases {
		bad.PID = 11
		bad.HasCreateTime = true
		bad.CreateTime = base
		t.Run(bad.CmdLine, func(t *testing.T) {
			h := t.TempDir()
			c, ex := writeDesktopCmd(t, h)
			writeInProgress(t, h, base, base.Add(60*time.Second))
			listed := bad
			if listed.ExePath == exe {
				listed.ExePath = ex
				listed.CmdLine = strings.ReplaceAll(listed.CmdLine, exe, ex)
			}
			now := base
			d := &Detector{
				Now:   func() time.Time { return now },
				Paths: Paths{UserProfile: h, LocalAppData: t.TempDir(), T3Cmd: c},
				List:  func() ([]Proc, error) { return []Proc{listed}, nil },
			}
			if busy, _ := d.Busy(); !busy {
				t.Fatal("expected the window to open")
			}
			now = base.Add(6 * time.Second)
			if busy, reason := d.Busy(); !busy {
				t.Fatalf("excluded process closed the window, reason=%q", reason)
			}
		})
	}

	writeInProgress(t, home, base, base.Add(60*time.Second))
	now := base
	listedExe := other
	d := &Detector{
		Now:   func() time.Time { return now },
		Paths: Paths{UserProfile: home, LocalAppData: t.TempDir(), T3Cmd: cmd},
		List: func() ([]Proc, error) {
			return []Proc{mainProc(listedExe, 12, base)}, nil
		},
	}
	if busy, _ := d.Busy(); !busy {
		t.Fatal("expected window to stay open for a non-matching exe")
	}
	// Point t3.cmd at the exe that is actually running.
	body := "\"" + other + "\" %*\r\n"
	if err := os.WriteFile(cmd, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	now = base.Add(6 * time.Second)
	if busy, reason := d.Busy(); busy {
		t.Fatalf("rewritten t3.cmd was not picked up, reason=%q", reason)
	}

	// Case-insensitive exe match.
	home4 := t.TempDir()
	cmd4, exe4 := writeDesktopCmd(t, home4)
	writeInProgress(t, home4, base, base.Add(60*time.Second))
	flipped := filepath.Join(filepath.Dir(exe4), strings.ToUpper(filepath.Base(exe4)))
	now = base
	d4 := &Detector{
		Now:   func() time.Time { return now },
		Paths: Paths{UserProfile: home4, LocalAppData: t.TempDir(), T3Cmd: cmd4},
		List:  func() ([]Proc, error) { return []Proc{mainProc(flipped, 13, base)}, nil },
	}
	if busy, _ := d4.Busy(); !busy {
		t.Fatal("expected the window to open")
	}
	now = base.Add(5 * time.Second)
	if busy, reason := d4.Busy(); busy {
		t.Fatalf("case-insensitive exe match failed, reason=%q", reason)
	}
}

func TestCreateTimeQueriedOnlyAfterExeMatch(t *testing.T) {
	home := t.TempDir()
	cmd, exe := writeDesktopCmd(t, home)
	base := time.UnixMilli(1_700_000_000_000)
	writeInProgress(t, home, base, base.Add(60*time.Second))
	var queried []int32
	d := &Detector{
		Now:   func() time.Time { return base },
		Paths: Paths{UserProfile: home, LocalAppData: t.TempDir(), T3Cmd: cmd},
		CreateTime: func(pid int32) (time.Time, bool) {
			queried = append(queried, pid)
			return base, true
		},
		List: func() ([]Proc, error) {
			return []Proc{
				{PID: 1, ExePath: filepath.Join(home, "other.exe"), CmdLine: "other"},
				{PID: 2, ExePath: exe, CmdLine: `"` + exe + `" --type=gpu-process`},
				{PID: 3, ExePath: exe, CmdLine: `"` + exe + `"`, HasCreateTime: true, CreateTime: base},
				{PID: 4, ExePath: exe, CmdLine: `"` + exe + `"`},
			}, nil
		},
	}
	if busy, _ := d.Busy(); !busy {
		t.Fatal("expected window open")
	}
	if len(queried) != 1 || queried[0] != 4 {
		t.Fatalf("CreateTime queries = %v, want [4]", queried)
	}
}

func TestBusy_SlowScanIsLogged(t *testing.T) {
	start := time.UnixMilli(1_700_000_000_000)
	now := start
	var logs []string
	d := &Detector{
		Now:  func() time.Time { return now },
		Stat: func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
		List: func() ([]Proc, error) {
			now = now.Add(3 * time.Second)
			return nil, nil
		},
		Log: func(msg string) { logs = append(logs, msg) },
		Paths: Paths{
			LocalAppData: t.TempDir(),
			UserProfile:  t.TempDir(),
		},
	}
	if busy, reason := d.Busy(); busy {
		t.Fatalf("slow scan must not by itself pause, reason=%q", reason)
	}
	if !contains(logs, "process scan took 3s") {
		t.Fatalf("logs = %v", logs)
	}
}

func TestWindow_SlowScanKeepsInstallerQuiet(t *testing.T) {
	home := t.TempDir()
	cmd, exe := writeDesktopCmd(t, home)
	local := t.TempDir()
	base := time.UnixMilli(1_700_000_000_000)
	writeInProgress(t, home, base, base.Add(5*time.Minute))
	now := base
	scans := 0
	d := &Detector{
		Now:   func() time.Time { return now },
		Paths: Paths{UserProfile: home, LocalAppData: local, T3Cmd: cmd},
		List: func() ([]Proc, error) {
			scans++
			if scans == 1 {
				now = now.Add(10 * time.Second)
				return []Proc{
					mainProc(exe, 3, base),
					{Name: "installer.exe", ExePath: filepath.Join(local, "t3code-updater", "installer.exe")},
				}, nil
			}
			return []Proc{mainProc(exe, 3, base)}, nil
		},
	}
	if busy, reason := d.Busy(); !busy {
		t.Fatalf("slow installer scan closed the window inside the sighting poll, reason=%q", reason)
	}
	post := base.Add(10 * time.Second)
	if !now.Equal(post) {
		t.Fatalf("clock after scan = %s, want %s", now.Sub(base), post.Sub(base))
	}
	now = post.Add(5*time.Second - time.Millisecond)
	if busy, _ := d.Busy(); !busy {
		t.Fatal("window closed before 5s after the post-scan sighting")
	}
	now = post.Add(5 * time.Second)
	if busy, reason := d.Busy(); busy {
		t.Fatalf("window still open 5s after the post-scan sighting, reason=%q", reason)
	}
}

func TestBusy_SlowScanUsesPostScanClockForRestartMarker(t *testing.T) {
	home := t.TempDir()
	base := time.UnixMilli(1_700_000_000_000)
	// 55s old at the start of the poll. A 10s scan puts it outside the 60s grace.
	writeRestartMarker(t, home, base.Add(-55*time.Second))
	now := base
	d := &Detector{
		Now:   func() time.Time { return now },
		Paths: Paths{LocalAppData: t.TempDir(), UserProfile: home},
		List: func() ([]Proc, error) {
			now = now.Add(10 * time.Second)
			return nil, nil
		},
	}
	if busy, reason := d.Busy(); busy {
		t.Fatalf("restart marker pause used the pre-scan clock, reason=%q", reason)
	}
}

func TestBusy_SlowScanUsesPostScanClockForUpdatedGrace(t *testing.T) {
	home := t.TempDir()
	cmd, exe := writeDesktopCmd(t, home)
	base := time.UnixMilli(1_700_000_000_000)
	now := base
	d := &Detector{
		Now:   func() time.Time { return now },
		Paths: Paths{UserProfile: home, LocalAppData: t.TempDir(), T3Cmd: cmd},
		List: func() ([]Proc, error) {
			now = now.Add(10 * time.Second)
			return []Proc{mainProc(exe, 4, base.Add(-25*time.Second))}, nil
		},
	}
	if busy, reason := d.Busy(); busy {
		t.Fatalf("--updated grace used the pre-scan clock, reason=%q", reason)
	}
}

func TestListSkipsCreateTimeUntilAsked(t *testing.T) {
	var creates int
	src := procReader{
		Pids:    func() ([]int32, error) { return []int32{4, 8, 12}, nil },
		Name:    func(pid int32) (string, error) { return fmt.Sprintf("p%d.exe", pid), nil },
		Exe:     func(pid int32) (string, error) { return fmt.Sprintf(`C:\p%d.exe`, pid), nil },
		Cmdline: func(int32) (string, error) { return "x", nil },
		CreateTime: func(int32) (int64, error) {
			creates++
			return 1_700_000_000_000, nil
		},
	}
	procs, err := src.list()
	if err != nil {
		t.Fatal(err)
	}
	if creates != 0 {
		t.Fatalf("list read create time %d times, want 0", creates)
	}
	if len(procs) != 3 || procs[1].PID != 8 || procs[1].Name != "p8.exe" || procs[1].ExePath != `C:\p8.exe` {
		t.Fatalf("procs = %+v", procs)
	}
	for _, p := range procs {
		if p.HasCreateTime || !p.CreateTime.IsZero() {
			t.Fatalf("list populated create time: %+v", p)
		}
	}
	ct, ok := src.creation(8)
	if !ok || !ct.Equal(time.UnixMilli(1_700_000_000_000)) {
		t.Fatalf("creation = %v ok=%v", ct, ok)
	}
	if creates != 1 {
		t.Fatalf("create-time lookups = %d, want 1", creates)
	}
	if _, ok := src.creation(0); ok || creates != 1 {
		t.Fatalf("pid 0 queried create time, creates=%d ok=%v", creates, ok)
	}

	dropped := procReader{
		Pids:    func() ([]int32, error) { return []int32{1}, nil },
		Cmdline: func(int32) (string, error) { return "only-cmd", nil },
		CreateTime: func(int32) (int64, error) {
			creates++
			return 1, nil
		},
	}
	got, err := dropped.list()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 || creates != 1 {
		t.Fatalf("blank name and exe still listed or counted create time: %+v creates=%d", got, creates)
	}
}

func TestUpdatedGraceDoesNotExtendClosedWindow(t *testing.T) {
	home := t.TempDir()
	cmd, exe := writeDesktopCmd(t, home)
	base := time.UnixMilli(1_700_000_000_000)
	writeInProgress(t, home, base, base.Add(60*time.Second))
	now := base
	d := &Detector{
		Now:   func() time.Time { return now },
		Paths: Paths{UserProfile: home, LocalAppData: t.TempDir(), T3Cmd: cmd},
		List:  func() ([]Proc, error) { return []Proc{mainProc(exe, 15, base)}, nil },
	}
	if busy, _ := d.Busy(); !busy {
		t.Fatal("expected the window to open")
	}
	now = base.Add(5 * time.Second)
	if busy, reason := d.Busy(); busy {
		t.Fatalf("window should close, reason=%q", reason)
	}
	// The relaunched process still carries --updated and is only 5s old.
	if busy, reason := d.Busy(); busy {
		t.Fatalf("--updated must not add a pause after the window closes, reason=%q", reason)
	}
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

func writeRestartMarker(t *testing.T, home string, mtime time.Time) {
	t.Helper()
	path := filepath.Join(home, ".t3", "runtime", "desktop-update-restart")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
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

func mainProc(exe string, pid int32, created time.Time) Proc {
	return Proc{
		PID:           pid,
		Name:          filepath.Base(exe),
		ExePath:       exe,
		CmdLine:       `"` + exe + `" --updated`,
		CreateTime:    created,
		HasCreateTime: true,
	}
}

func newFallbackDetector(home, cmd string, now *time.Time, proc Proc) *Detector {
	return &Detector{
		Now:   func() time.Time { return *now },
		Paths: Paths{UserProfile: home, LocalAppData: filepath.Join(home, "local"), T3Cmd: cmd},
		List:  func() ([]Proc, error) { return []Proc{proc}, nil },
	}
}

func contains(lines []string, want string) bool {
	for _, line := range lines {
		if strings.Contains(line, want) {
			return true
		}
	}
	return false
}
