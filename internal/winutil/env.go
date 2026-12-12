//go:build windows

package winutil

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf16"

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
	index := make(map[string]int, len(out)+len(overlay))
	for i, entry := range out {
		index[strings.ToUpper(envKey(entry))] = i
	}
	keys := make([]string, 0, len(overlay))
	for k := range overlay {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		entry := k + "=" + overlay[k]
		uk := strings.ToUpper(k)
		if i, ok := index[uk]; ok {
			out[i] = entry
			continue
		}
		index[uk] = len(out)
		out = append(out, entry)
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

// envNameLess orders variable names the way Windows sorts an environment
// block: case-insensitive, by UTF-16 code unit, on the name alone. Go's string
// comparison works on UTF-8 bytes, which disagrees with UTF-16 for characters
// above U+FFFF versus U+E000-U+FFFF.
func envNameLess(a, b string) bool {
	ua := utf16Upper(a)
	ub := utf16Upper(b)
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}

func utf16Upper(s string) []uint16 {
	return utf16.Encode([]rune(strings.ToUpper(s)))
}

func dedupeEnv(env []string) []string {
	out := make([]string, 0, len(env))
	index := make(map[string]int, len(env))
	for _, entry := range env {
		if entry == "" {
			continue
		}
		uk := strings.ToUpper(envKey(entry))
		if i, ok := index[uk]; ok {
			out[i] = entry
			continue
		}
		index[uk] = len(out)
		out = append(out, entry)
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
