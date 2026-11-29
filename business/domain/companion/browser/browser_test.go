package browser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jroedel/agent-boot/business/domain/companion"
)

type rig struct {
	b       *Browser
	home    string
	proc    string
	desktop bool
	started [][]string
}

// newRig makes a home with Chrome set up, an empty /proc, and someone
// logged into the desktop; a test takes away what it is about.
func newRig(t *testing.T) *rig {
	t.Helper()

	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "google-chrome"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", bin)

	r := &rig{home: t.TempDir(), proc: t.TempDir(), desktop: true}
	r.write(".config/google-chrome/NativeMessagingHosts/"+nativeHost, "{}")

	r.b = New(Config{
		Machine: "desk",
		Unit:    "agent-boot-browser",
		Home:    r.home,
		Proc:    r.proc,
		Desktop: func(context.Context) bool { return r.desktop },
		Start: func(_ context.Context, unit string, argv []string) error {
			r.started = append(r.started, append([]string{unit}, argv...))
			return nil
		},
	})

	return r
}

func (r *rig) write(rel, body string) {
	path := filepath.Join(r.home, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		panic(err)
	}

	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		panic(err)
	}
}

// process puts a process named comm, owned by this user, in /proc.
func (r *rig) process(t *testing.T, pid, comm string) {
	t.Helper()

	dir := filepath.Join(r.proc, pid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "comm"), []byte(comm+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestChromeIsStartedWithTheWakePageWhenNoneIsRunning(t *testing.T) {
	r := newRig(t)
	r.process(t, "100", "bash")

	if err := r.b.Ensure(t.Context()); err != nil {
		t.Fatal(err)
	}

	want := []string{"agent-boot-browser", "google-chrome", "https://claude.ai/chrome"}
	if len(r.started) != 1 || !slices.Equal(r.started[0], want) {
		t.Errorf("started %q", r.started)
	}
}

func TestARunningChromeIsLeftAlone(t *testing.T) {
	r := newRig(t)
	r.process(t, "200", "chrome")

	if err := r.b.Ensure(t.Context()); err != nil {
		t.Fatal(err)
	}

	if len(r.started) != 0 {
		t.Errorf("started %q", r.started)
	}
}

func TestNoBrowserWithoutADesktop(t *testing.T) {
	r := newRig(t)
	r.desktop = false

	a := r.b.Check(t.Context())
	if a.Available || !strings.Contains(a.Problem, "Nobody is logged into the desktop on desk") {
		t.Errorf("availability = %+v", a)
	}

	err := r.b.Ensure(t.Context())
	if u, ok := errors.AsType[companion.Unavailable](err); !ok || u.Problem != a.Problem {
		t.Errorf("err = %v", err)
	}

	if len(r.started) != 0 {
		t.Error("Chrome was started with nobody logged in")
	}
}

func TestNoBrowserWithoutTheExtensionsHost(t *testing.T) {
	r := newRig(t)
	if err := os.RemoveAll(filepath.Join(r.home, ".config")); err != nil {
		t.Fatal(err)
	}

	if a := r.b.Check(t.Context()); a.Available || !strings.Contains(a.Problem, "claude --chrome") {
		t.Errorf("availability = %+v", a)
	}

	r.write(".config/chromium/NativeMessagingHosts/"+nativeHost, "{}")

	if a := r.b.Check(t.Context()); !a.Available {
		t.Errorf("Chromium's host wasn't found: %+v", a)
	}
}

func TestNoBrowserWithoutChrome(t *testing.T) {
	r := newRig(t)
	t.Setenv("PATH", t.TempDir())

	if a := r.b.Check(t.Context()); a.Available || !strings.Contains(a.Problem, "google-chrome") {
		t.Errorf("availability = %+v", a)
	}
}
