//go:build windows

package winutil

import (
	"golang.org/x/sys/windows"

	"t3tray/internal/paths"
)

// TryTrayInstance acquires the single-instance mutex for this tray.
// The name follows paths.TrayBaseName, including a T3TRAY_INSTANCE suffix.
func TryTrayInstance() (windows.Handle, bool) {
	return TrySingleInstance(paths.TrayBaseName())
}

// TrySingleInstance returns a handle that must be kept open, or nil if another instance exists.
func TrySingleInstance(name string) (windows.Handle, bool) {
	name16, _ := windows.UTF16PtrFromString(`Local\` + name)
	h, err := windows.CreateMutex(nil, false, name16)
	if err != nil {
		if err == windows.ERROR_ALREADY_EXISTS {
			if h != 0 {
				windows.CloseHandle(h)
			}
			return 0, false
		}
		return 0, false
	}
	if windows.GetLastError() == windows.ERROR_ALREADY_EXISTS {
		windows.CloseHandle(h)
		return 0, false
	}
	return h, true
}
