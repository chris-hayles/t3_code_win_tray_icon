//go:build windows

package supervisor

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"unicode/utf16"

	"t3tray/internal/winutil"
)

func TestServeEnvBlock_InheritedFallback(t *testing.T) {
	var buf bytes.Buffer
	s := &Supervisor{
		logOut: &buf,
		freshEnv: func(map[string]string) ([]string, error) {
			return nil, errors.New("open token")
		},
	}
	block := s.ServeEnvBlock()
	if block != nil {
		t.Fatal("expected a nil block")
	}
	got := buf.String()
	if strings.Contains(got, "=") || strings.Contains(got, "USERPROFILE") || strings.Contains(got, "T3CODE_HOME") {
		t.Fatal("log includes an environment name or value")
	}
	if !strings.Contains(got, "serve env: inherited (open token)") {
		t.Fatal("log missing the inherited fallback line")
	}
}

func TestServeEnvBlock_BlockErrorFallsBack(t *testing.T) {
	var buf bytes.Buffer
	s := &Supervisor{
		logOut: &buf,
		freshEnv: func(map[string]string) ([]string, error) {
			return []string{"A=bad\x00value"}, nil
		},
	}
	if block := s.ServeEnvBlock(); block != nil {
		t.Fatal("expected a nil block")
	}
	got := buf.String()
	if strings.Contains(got, "bad") || strings.Contains(got, "USERPROFILE") {
		t.Fatal("log includes an environment name or value")
	}
	if !strings.Contains(got, "serve env: inherited (") {
		t.Fatal("log missing the inherited fallback line")
	}
}

func TestServeEnvBlock_FreshAppliesOverlay(t *testing.T) {
	var buf bytes.Buffer
	s := &Supervisor{
		logOut: &buf,
		freshEnv: func(overlay map[string]string) ([]string, error) {
			return winutil.ApplyEnvOverlay([]string{"ZZ=1", "PATH=C:\\Windows"}, overlay), nil
		},
	}
	block := s.ServeEnvBlock()
	got := buf.String()
	if strings.Contains(got, "=") || strings.Contains(got, "USERPROFILE") || strings.Contains(got, "PATH") {
		t.Fatal("log includes an environment name or value")
	}
	if !strings.Contains(got, "serve env: fresh") {
		t.Fatal("log missing the fresh line")
	}
	entries := decodeBlock(block)
	if v, ok := lookup(entries, "USERPROFILE"); !ok || v != os.Getenv("USERPROFILE") {
		t.Fatal("block USERPROFILE is not the tray value")
	}
	wantHome, haveHome := os.LookupEnv("T3CODE_HOME")
	gotHome, blockHasHome := lookup(entries, "T3CODE_HOME")
	if haveHome != blockHasHome {
		t.Fatal("T3CODE_HOME presence does not match the tray")
	}
	if haveHome && gotHome != wantHome {
		t.Fatal("T3CODE_HOME value does not match the tray")
	}
	if _, ok := lookup(entries, "PATH"); !ok {
		t.Fatal("PATH was dropped")
	}
	text := string(utf16.Decode(block))
	if !strings.HasSuffix(text, "\x00\x00") {
		t.Fatal("block is not double-NUL terminated")
	}
}

func decodeBlock(block []uint16) []string {
	text := string(utf16.Decode(block))
	parts := strings.Split(text, "\x00")
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func lookup(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		k, v, ok := strings.Cut(env[i], "=")
		if ok && strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}
