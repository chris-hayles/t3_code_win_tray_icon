//go:build windows

package winutil

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf16"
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
