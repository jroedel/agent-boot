package desktop

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// bin makes a directory of empty executables and puts only it on PATH.
func bin(t *testing.T, names ...string) string {
	t.Helper()

	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("PATH", dir)

	return dir
}

func TestTheTerminalIsTheUsersOwnFirst(t *testing.T) {
	dir := bin(t, "xdg-terminal-exec", "x-terminal-emulator")

	got, err := TerminalArgv(nil, []string{"agent-boot", "attach"})
	if err != nil || !slices.Equal(got, []string{filepath.Join(dir, "xdg-terminal-exec"), "agent-boot", "attach"}) {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestDebiansTerminalTakesTheCommandAfterE(t *testing.T) {
	dir := bin(t, "x-terminal-emulator")

	got, err := TerminalArgv(nil, []string{"agent-boot", "attach"})
	if err != nil || !slices.Equal(got, []string{filepath.Join(dir, "x-terminal-emulator"), "-e", "agent-boot", "attach"}) {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestTheConfigsTerminalWins(t *testing.T) {
	bin(t, "xdg-terminal-exec")

	override := []string{"ptyxis", "--new-window", "--"}

	got, _ := TerminalArgv(override, []string{"agent-boot", "attach"})
	if !slices.Equal(got, []string{"ptyxis", "--new-window", "--", "agent-boot", "attach"}) {
		t.Errorf("got %q", got)
	}

	if len(override) != 3 {
		t.Error("the config's slice was changed")
	}
}

func TestNoTerminalIsSaidPlainly(t *testing.T) {
	bin(t)

	if _, err := TerminalArgv(nil, []string{"x"}); err != ErrNoTerminal {
		t.Errorf("err = %v", err)
	}
}

func TestExecArgumentsAreQuotedForTheDesktopNotAShell(t *testing.T) {
	for in, want := range map[string]string{
		"/home/me/.local/bin/agent-boot": "/home/me/.local/bin/agent-boot",
		"attach":                         "attach",
		"/home/my files/agent-boot":      `"/home/my files/agent-boot"`,
		`a"b`:                            `"a\\"b"`,
		`$HOME`:                          `"\\$HOME"`,
		`back\slash`:                     `"back\\\\slash"`,
		"100%":                           "100%%",
		"":                               `""`,
	} {
		if got := quote(in); got != want {
			t.Errorf("quote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestTheLoginEntryFollowsTheConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	a := Autostart{Name: "agent-boot-attach", Title: "agent-boot sessions", Comment: "Shows them.", Exec: []string{"/bin/agent-boot", "attach", "--new-window"}}
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "autostart", "agent-boot-attach.desktop")

	if changed, err := Keep(a, true); err != nil || !changed {
		t.Fatalf("first write: %v, %v", changed, err)
	}

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(b), "\nExec=/bin/agent-boot attach --new-window\n") || !strings.HasPrefix(string(b), "[Desktop Entry]\n") {
		t.Errorf("file:\n%s", b)
	}

	if changed, _ := Keep(a, true); changed {
		t.Error("an unchanged entry was written again")
	}

	if changed, err := Keep(a, false); err != nil || !changed {
		t.Fatalf("remove: %v, %v", changed, err)
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("the entry is still there")
	}

	if changed, err := Keep(a, false); err != nil || changed {
		t.Errorf("removing a missing entry: %v, %v", changed, err)
	}
}
