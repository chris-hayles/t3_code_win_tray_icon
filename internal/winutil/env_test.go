//go:build windows

package winutil

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestEnvironmentBlock_SortedDoubleNUL(t *testing.T) {
	block, err := EnvironmentBlock([]string{"ZZ=1", "AA=2", "MM=3", "aa=9"})
	if err != nil {
		t.Fatal(err)
	}
	got := string(utf16.Decode(block))
	want := "aa=9\x00MM=3\x00ZZ=1\x00\x00"
	if got != want {
		t.Fatalf("block = %q", got)
	}
}

func TestEnvironmentBlock_EmptyIsDoubleNUL(t *testing.T) {
	block, err := EnvironmentBlock(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(block) != 2 || block[0] != 0 || block[1] != 0 {
		t.Fatalf("empty block len=%d", len(block))
	}
}

func TestEnvironmentBlock_RejectsNUL(t *testing.T) {
	_, err := EnvironmentBlock([]string{"A=1", "B=bad\x00value"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "bad") {
		t.Fatal("error includes the entry value")
	}
}

func TestApplyEnvOverlay_UserProfileAndHome(t *testing.T) {
	base := []string{"PATH=C:\\Windows", "USERPROFILE=C:\\old", "userprofile=C:\\dup"}

	replaced := ApplyEnvOverlay(base, map[string]string{"USERPROFILE": `C:\new`})
	if n := countKey(replaced, "USERPROFILE"); n != 1 {
		t.Fatalf("USERPROFILE count = %d", n)
	}
	if got := valueOf(replaced, "USERPROFILE"); got != `C:\new` {
		t.Fatal("USERPROFILE was not replaced")
	}
	if countKey(replaced, "T3CODE_HOME") != 0 {
		t.Fatal("T3CODE_HOME was set without being given")
	}
	if valueOf(replaced, "PATH") != `C:\Windows` {
		t.Fatal("PATH changed")
	}

	withHome := ApplyEnvOverlay(base, map[string]string{
		"USERPROFILE": `C:\new`,
		"T3CODE_HOME": `D:\home`,
	})
	if valueOf(withHome, "T3CODE_HOME") != `D:\home` {
		t.Fatal("T3CODE_HOME was not set")
	}

	kept := ApplyEnvOverlay(
		[]string{"T3CODE_HOME=C:\\reg", "USERPROFILE=C:\\old"},
		map[string]string{"USERPROFILE": `C:\new`},
	)
	if valueOf(kept, "T3CODE_HOME") != `C:\reg` {
		t.Fatal("registry T3CODE_HOME was dropped")
	}
	if valueOf(kept, "USERPROFILE") != `C:\new` {
		t.Fatal("USERPROFILE was not replaced")
	}
}

func TestFreshUserEnvironment_ReadError(t *testing.T) {
	orig := readTokenEnviron
	t.Cleanup(func() { readTokenEnviron = orig })
	readTokenEnviron = func() ([]string, error) {
		return []string{"SECRET=value"}, errors.New("open token")
	}
	env, err := FreshUserEnvironment(map[string]string{"USERPROFILE": `C:\new`})
	if err == nil {
		t.Fatal("expected an error")
	}
	if env != nil {
		t.Fatal("expected a nil environment")
	}
	if !strings.Contains(err.Error(), "open token") {
		t.Fatal("error dropped the cause")
	}
	if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "USERPROFILE") {
		t.Fatal("error includes an environment name or value")
	}
}

func TestFreshUserEnvironment_SessionVariablesDefined(t *testing.T) {
	env, err := FreshUserEnvironment(nil)
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	for _, name := range []string{"USERNAME", "USERDOMAIN", "PATH", "COMSPEC", "LOCALAPPDATA", "APPDATA"} {
		if _, ok := lookupEnv(env, name); !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("undefined: %s", strings.Join(missing, ", "))
	}
}

func TestFreshUserEnvironment_OverlayReplacesProfileAndHome(t *testing.T) {
	const (
		profile = `C:\t3tray-userprofile-test`
		home    = `C:\t3tray-t3code-home-test`
	)
	env, err := FreshUserEnvironment(map[string]string{
		"USERPROFILE": profile,
		"T3CODE_HOME": home,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := lookupEnv(env, "USERPROFILE"); !ok || got != profile {
		t.Fatal("USERPROFILE overlay was not applied")
	}
	if got, ok := lookupEnv(env, "T3CODE_HOME"); !ok || got != home {
		t.Fatal("T3CODE_HOME overlay was not applied")
	}
	var missing []string
	for _, name := range []string{"USERNAME", "USERDOMAIN", "PATH", "COMSPEC", "LOCALAPPDATA", "APPDATA"} {
		if _, ok := lookupEnv(env, name); !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("undefined: %s", strings.Join(missing, ", "))
	}
}

func countKey(env []string, key string) int {
	n := 0
	for _, entry := range env {
		if strings.EqualFold(envKey(entry), key) {
			n++
		}
	}
	return n
}

func valueOf(env []string, key string) string {
	v, _ := lookupEnv(env, key)
	return v
}

func lookupEnv(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if !strings.EqualFold(envKey(env[i]), key) {
			continue
		}
		entry := env[i]
		k := envKey(entry)
		if len(entry) < len(k)+1 || entry[len(k)] != '=' {
			return "", true
		}
		return entry[len(k)+1:], true
	}
	return "", false
}

// Windows sorts environment names by uppercase UTF-16 code unit. Go's UTF-8
// string order disagrees for U+10000 (surrogates 0xD800...) versus U+E000, and
// a name must sort before a longer name it prefixes even when '=' sorts after
// the next character ("A" before "A-B").
func TestEnvironmentBlock_SortsLikeWindowsOrdinal(t *testing.T) {
	high := "X\U00010000"
	priv := "X"
	env := []string{priv + "=2", high + "=1", "A-B=4", "A=3", "b=5"}
	block, err := EnvironmentBlock(env)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range splitBlock(block) {
		names = append(names, envKey(entry))
	}
	want := []string{"A", "A-B", "b", high, priv}
	if len(names) != len(want) {
		t.Fatalf("names = %q, want %q", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("names = %q, want %q", names, want)
		}
	}
	compare := windows.NewLazySystemDLL("kernel32.dll").NewProc("CompareStringOrdinal")
	for i := 0; i+1 < len(names); i++ {
		a, _ := windows.UTF16FromString(names[i])
		b, _ := windows.UTF16FromString(names[i+1])
		r, _, _ := compare.Call(
			uintptr(unsafe.Pointer(&a[0])), uintptr(len(a)-1),
			uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)-1), 1)
		if r != 1 { // CSTR_LESS_THAN
			t.Fatalf("CompareStringOrdinal(%q, %q) = %d, want 1", names[i], names[i+1], r)
		}
	}
}

func splitBlock(block []uint16) []string {
	var out []string
	start := 0
	for i, c := range block {
		if c != 0 {
			continue
		}
		if i == start {
			break
		}
		out = append(out, windows.UTF16ToString(block[start:i]))
		start = i + 1
	}
	return out
}

// Go's strings.ToUpper disagrees with Windows ordinal ignore-case for some
// names: "ı" (U+0131) uppercases to "I" in Go but not in Windows, and Go folds
// "µ" (U+00B5) and "Μ" (U+039C) together where Windows keeps them distinct.
func TestEnvironmentBlock_UsesWindowsCaseRules(t *testing.T) {
	dotless := "X\u0131"
	block, err := EnvironmentBlock([]string{dotless + "=1", "XJ=2"})
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, entry := range splitBlock(block) {
		names = append(names, envKey(entry))
	}
	if len(names) != 2 || names[0] != "XJ" || names[1] != dotless {
		t.Fatalf("names = %q, want [XJ %q]", names, dotless)
	}

	micro, mu := "X\u00b5", "X\u039c"
	out := ApplyEnvOverlay([]string{micro + "=1", mu + "=2"}, nil)
	if len(out) != 2 {
		t.Fatalf("distinct names collapsed: %q", out)
	}
	out = ApplyEnvOverlay([]string{"Path=a", "PATH=b", "UserProfile=c"}, map[string]string{"USERPROFILE": "d"})
	if len(out) != 2 || out[0] != "PATH=b" || out[1] != "USERPROFILE=d" {
		t.Fatalf("ascii case folding = %q", out)
	}
}
