//go:build windows

package winutil

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// readTokenEnviron is the registry environment read. Tests replace it.
var readTokenEnviron = readProcessTokenEnviron

// TrayEnvOverlay is the launch environment the server must share with the tray.
// USERPROFILE is always the tray's own value. T3CODE_HOME is included only
// when the tray process has that variable set.
func TrayEnvOverlay() map[string]string {
	overlay := map[string]string{
		"USERPROFILE": os.Getenv("USERPROFILE"),
	}
	if v, ok := os.LookupEnv("T3CODE_HOME"); ok {
		overlay["T3CODE_HOME"] = v
	}
	return overlay
}

// FreshUserEnvironment reads the current user and system environment from the
// registry and applies overlay. Keys in overlay replace existing names.
// A key is matched without regard to case.
//
// The token comes from OpenProcessToken on the current process. CreateEnvironmentBlock
// on the GetCurrentProcessToken pseudo-handle omits USERNAME and USERDOMAIN.
func FreshUserEnvironment(overlay map[string]string) ([]string, error) {
	base, err := readTokenEnviron()
	if err != nil {
		return nil, fmt.Errorf("user environment: %w", err)
	}
	return ApplyEnvOverlay(base, overlay), nil
}

func readProcessTokenEnviron() ([]string, error) {
	var token windows.Token
	err := windows.OpenProcessToken(
		windows.CurrentProcess(),
		windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE,
		&token,
	)
	if err != nil {
		return nil, err
	}
	defer token.Close()
	return token.Environ(false)
}

// ApplyEnvOverlay returns base with overlay applied. Overlay keys replace a
// matching name. Keys absent from overlay are left as they are, so a registry
// T3CODE_HOME stays when the tray did not set one.
func ApplyEnvOverlay(base []string, overlay map[string]string) []string {
	out := dedupeEnv(base)
	keys := make([]string, 0, len(overlay))
	for k := range overlay {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = putEnv(out, k+"="+overlay[k])
	}
	return out
}

// EnvironmentBlock converts env into the UTF-16 block CreateProcess expects
// when CREATE_UNICODE_ENVIRONMENT is set: sorted NAME=value entries, each
// NUL-terminated, with an extra NUL after the last. Duplicate names collapse
// to the last value. A nil or empty env is an empty block, not a request to
// inherit.
func EnvironmentBlock(env []string) ([]uint16, error) {
	entries := dedupeEnv(env)
	sort.SliceStable(entries, func(i, j int) bool {
		return envNameLess(envKey(entries[i]), envKey(entries[j]))
	})
	if len(entries) == 0 {
		return []uint16{0, 0}, nil
	}
	block := make([]uint16, 0)
	for _, entry := range entries {
		if strings.IndexByte(entry, 0) >= 0 {
			return nil, fmt.Errorf("environment entry contains NUL")
		}
		u, err := windows.UTF16FromString(entry)
		if err != nil {
			return nil, err
		}
		block = append(block, u...)
	}
	block = append(block, 0)
	return block, nil
}

var procCompareStringOrdinal = windows.NewLazySystemDLL("kernel32.dll").NewProc("CompareStringOrdinal")

// compareEnvNames compares variable names exactly as Windows does for an
// environment block: CompareStringOrdinal with bIgnoreCase. Go's
// strings.ToUpper and UTF-8 byte order both disagree with it for some
// non-ASCII names, so sorting and duplicate matching both go through here.
// It returns -1, 0 or 1.
func compareEnvNames(a, b string) int {
	ua := utf16.Encode([]rune(a))
	ub := utf16.Encode([]rune(b))
	var pa, pb *uint16
	if len(ua) > 0 {
		pa = &ua[0]
	}
	if len(ub) > 0 {
		pb = &ub[0]
	}
	r, _, _ := procCompareStringOrdinal.Call(
		uintptr(unsafe.Pointer(pa)), uintptr(len(ua)),
		uintptr(unsafe.Pointer(pb)), uintptr(len(ub)), 1)
	// CSTR_LESS_THAN=1, CSTR_EQUAL=2, CSTR_GREATER_THAN=3; 0 means failure,
	// which only happens on invalid arguments. Fall back to code-unit order.
	if r >= 1 && r <= 3 {
		return int(r) - 2
	}
	return strings.Compare(a, b)
}

func envNameLess(a, b string) bool {
	return compareEnvNames(a, b) < 0
}

// putEnv replaces the entry whose name matches entry's (Windows rules) or
// appends it.
func putEnv(env []string, entry string) []string {
	key := envKey(entry)
	for i, existing := range env {
		if compareEnvNames(envKey(existing), key) == 0 {
			env[i] = entry
			return env
		}
	}
	return append(env, entry)
}

// dedupeEnv collapses entries with the same name (Windows rules) to the last
// value, keeping first-seen order. Environments are small, so the quadratic
// scan is fine.
func dedupeEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if entry == "" {
			continue
		}
		out = putEnv(out, entry)
	}
	return out
}

func envKey(entry string) string {
	i := strings.IndexByte(entry, '=')
	if i < 0 {
		return entry
	}
	if i == 0 {
		j := strings.IndexByte(entry[1:], '=')
		if j >= 0 {
			return entry[:1+j]
		}
		return entry
	}
	return entry[:i]
}
