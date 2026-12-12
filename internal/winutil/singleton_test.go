//go:build windows

package winutil

import (
	"os"
	"strconv"
	"testing"

	"golang.org/x/sys/windows"

	"t3tray/internal/paths"
)

func TestTryTrayInstance_UsesInstanceSuffix(t *testing.T) {
	id := "unit" + strconv.Itoa(os.Getpid())
	t.Setenv("T3TRAY_INSTANCE", id)
	if got, want := paths.TrayBaseName(), "T3ServeTray-"+id; got != want {
		t.Fatalf("base name = %s", got)
	}
	h, ok := TryTrayInstance()
	if !ok || h == 0 {
		t.Fatal("expected to hold the test instance mutex")
	}
	defer windows.CloseHandle(h)
	h2, ok2 := TrySingleInstance(paths.TrayBaseName())
	if ok2 {
		if h2 != 0 {
			windows.CloseHandle(h2)
		}
		t.Fatal("second open of the suffixed mutex succeeded")
	}
}
