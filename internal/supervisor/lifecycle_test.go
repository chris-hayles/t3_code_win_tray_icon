//go:build windows

package supervisor

import (
	"bytes"
	"os"
	"runtime/debug"
	"strings"
	"testing"
)

func TestFormatTrayStartAndExit(t *testing.T) {
	if got, want := formatTrayStart(4, `C:\tray.exe`, ""), `tray start pid=4 exe=C:\tray.exe`; got != want {
		t.Fatalf("got %q", got)
	}
	if got, want := formatTrayStart(4, `C:\tray.exe`, "v1.2.3"), `tray start pid=4 exe=C:\tray.exe version=v1.2.3`; got != want {
		t.Fatalf("got %q", got)
	}
	if got, want := formatTrayExit("exit"), "tray exit (exit)"; got != want {
		t.Fatalf("got %q", got)
	}
	if got, want := formatTrayExit("onExit"), "tray exit (onExit)"; got != want {
		t.Fatalf("got %q", got)
	}
}

func TestVersionFromBuildInfo(t *testing.T) {
	if versionFromBuildInfo(nil) != "" {
		t.Fatal("nil info")
	}
	if versionFromBuildInfo(&debug.BuildInfo{}) != "" {
		t.Fatal("empty version")
	}
	if versionFromBuildInfo(&debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}) != "" {
		t.Fatal("development version")
	}
	if got := versionFromBuildInfo(&debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}}); got != "v1.2.3" {
		t.Fatalf("got %q", got)
	}
}

func TestLogTrayStart_MatchesFormatter(t *testing.T) {
	var buf bytes.Buffer
	s := &Supervisor{logOut: &buf}
	s.LogTrayStart()
	info, _ := debug.ReadBuildInfo()
	exe, err := os.Executable()
	if err != nil {
		exe = "(unavailable)"
	}
	want := formatTrayStart(os.Getpid(), exe, versionFromBuildInfo(info))
	got := buf.String()
	if !strings.Contains(got, want) {
		t.Fatal("start line mismatch")
	}
	if strings.Contains(got, "token=") || strings.Contains(got, "T3CODE_HOME") || strings.Contains(got, "USERNAME=") {
		t.Fatal("start line includes a token or environment value")
	}
	if versionFromBuildInfo(info) == "" && strings.Contains(got, "version=") {
		t.Fatal("unset version was logged")
	}
}

func TestLogTrayExit_FirstReasonWins(t *testing.T) {
	var buf bytes.Buffer
	s := &Supervisor{logOut: &buf}
	s.LogTrayExit("exit")
	s.LogTrayExit("onExit")
	got := buf.String()
	if strings.Count(got, "tray exit") != 1 {
		t.Fatalf("exit lines = %d", strings.Count(got, "tray exit"))
	}
	if !strings.Contains(got, "tray exit (exit)") {
		t.Fatal("missing exit reason")
	}
	if strings.Contains(got, "onExit") {
		t.Fatal("second reason was logged")
	}
}
