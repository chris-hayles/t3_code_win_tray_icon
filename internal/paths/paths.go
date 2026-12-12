package paths

import (
	"os"
	"path/filepath"
)

func UserProfile() string {
	return os.Getenv("USERPROFILE")
}

func LocalAppData() string {
	return os.Getenv("LOCALAPPDATA")
}

func AppData() string {
	return os.Getenv("APPDATA")
}

func T3Cmd() string {
	return filepath.Join(UserProfile(), ".t3", "bin", "t3.cmd")
}

func ServerRuntimeJSON() string {
	return filepath.Join(UserProfile(), ".t3", "userdata", "server-runtime.json")
}

func DesktopSettingsJSON() string {
	return filepath.Join(UserProfile(), ".t3", "userdata", "desktop-settings.json")
}

// TrayBaseName is the single-instance mutex name and the log directory name.
// T3TRAY_INSTANCE, when it is a token of letters, digits, `.`, `_`, or `-`,
// suffixes that name so a test tray can run beside the user's tray.
func TrayBaseName() string {
	name := "T3ServeTray"
	if id := trayInstanceID(); id != "" {
		name += "-" + id
	}
	return name
}

func trayInstanceID() string {
	// Validate the raw value: whitespace is outside the allowed set, so " test "
	// keeps the production name rather than being trimmed into a valid one.
	id := os.Getenv("T3TRAY_INSTANCE")
	if id == "" {
		return ""
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-':
		default:
			return ""
		}
	}
	return id
}

func TrayDataDir() string {
	return filepath.Join(LocalAppData(), TrayBaseName())
}

func ServeLog() string {
	return filepath.Join(TrayDataDir(), "t3-serve.log")
}

func SupervisorLog() string {
	return filepath.Join(TrayDataDir(), "supervisor.log")
}

func StartupShortcut() string {
	return filepath.Join(AppData(), "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "T3 Serve Tray.lnk")
}

func T3CodeFallbackExe() string {
	return filepath.Join(LocalAppData(), "Programs", "t3code", "T3 Code (Beta).exe")
}

const ServeArgs = "serve --host 127.0.0.1"
