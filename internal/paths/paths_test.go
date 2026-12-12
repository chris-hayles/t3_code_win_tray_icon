package paths

import (
	"path/filepath"
	"testing"
)

func TestTrayDataDir_InstanceSuffix(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)

	t.Setenv("T3TRAY_INSTANCE", "")
	if got, want := TrayDataDir(), filepath.Join(dir, "T3ServeTray"); got != want {
		t.Fatalf("default dir = %s", got)
	}
	if TrayBaseName() != "T3ServeTray" {
		t.Fatalf("default base = %s", TrayBaseName())
	}

	t.Setenv("T3TRAY_INSTANCE", " test ")
	if got, want := TrayBaseName(), "T3ServeTray"; got != want {
		t.Fatalf("whitespace instance base = %s", got)
	}

	t.Setenv("T3TRAY_INSTANCE", "test")
	if got, want := TrayBaseName(), "T3ServeTray-test"; got != want {
		t.Fatalf("base = %s", got)
	}
	if got, want := TrayDataDir(), filepath.Join(dir, "T3ServeTray-test"); got != want {
		t.Fatalf("instance dir = %s", got)
	}

	t.Setenv("T3TRAY_INSTANCE", `..\escape`)
	if got, want := TrayDataDir(), filepath.Join(dir, "T3ServeTray"); got != want {
		t.Fatalf("unsafe instance dir = %s", got)
	}
}
