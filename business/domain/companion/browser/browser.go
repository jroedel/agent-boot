// Package browser is the browser companion: a Chrome window an agent can
// drive, with the user's own profile (docs/04-drivers.md, "The browser
// companion").
//
// Ensure starts Chrome when this user has none running, opening
// https://claude.ai/chrome. That page is what wakes the Claude extension:
// tested on 2026-11-28, a Chrome started without it left the extension
// disconnected for minutes, and one started with it connected at once.
// There is no readiness check, because nothing local tells a connected
// extension from a disconnected one; the agent's browser tools connect when
// they are first used.
package browser

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jroedel/agent-boot/business/domain/companion"
)

// Name is this companion's name.
const Name = "browser"

// WakeURL is the page Chrome opens, which connects the Claude extension.
const WakeURL = "https://claude.ai/chrome"

// nativeHost is the Claude Code extension's native messaging host. Claude
// Code writes its manifest into Chrome's profile directory the first time it
// is used with the browser; without it, the extension can't reach a session.
const nativeHost = "com.anthropic.claude_code_browser_extension.json"

// Config is what the companion needs.
type Config struct {
	// Machine is this machine's name, for the sentences a person reads.
	Machine string

	// Command starts Chrome; ["google-chrome"] by default.
	Command []string

	// Unit names the transient unit Chrome runs in.
	Unit string

	// Home and Proc are the home directory and /proc; tests use their own.
	Home string
	Proc string

	// Desktop reports whether this user is logged into the desktop, and
	// Start runs argv as a transient unit of the user's manager.
	Desktop func(ctx context.Context) bool
	Start   func(ctx context.Context, unit string, argv []string) error
}

// Browser is the browser companion.
type Browser struct {
	cfg Config
}

// New makes the companion.
func New(cfg Config) *Browser {
	if len(cfg.Command) == 0 {
		cfg.Command = []string{"google-chrome"}
	}

	if cfg.Home == "" {
		cfg.Home, _ = os.UserHomeDir()
	}

	if cfg.Proc == "" {
		cfg.Proc = "/proc"
	}

	return &Browser{cfg: cfg}
}

// Name is "browser".
func (b *Browser) Name() string { return Name }

// Check reports whether a browser can be had now: someone is logged into the
// desktop for it to open on, Chrome is installed, and the Claude extension's
// native host is set up.
func (b *Browser) Check(ctx context.Context) companion.Availability {
	if b.cfg.Desktop == nil || !b.cfg.Desktop(ctx) {
		return unavailable("Nobody is logged into the desktop on %s, so there's no browser: start without it, or log in first.", b.cfg.Machine)
	}

	if _, err := exec.LookPath(b.cfg.Command[0]); err != nil {
		return unavailable("Chrome (%s) isn't installed on %s, or isn't on the service's PATH.", b.cfg.Command[0], b.cfg.Machine)
	}

	if !b.hostSetUp() {
		return unavailable("The Claude extension isn't set up in Chrome on %s: run `claude --chrome` there once.", b.cfg.Machine)
	}

	return companion.Availability{Available: true}
}

func unavailable(format string, args ...any) companion.Availability {
	return companion.Availability{Problem: fmt.Sprintf(format, args...)}
}

// hostSetUp reports whether the extension's native host manifest is in
// Chrome's profile, or Chromium's.
func (b *Browser) hostSetUp() bool {
	for _, dir := range []string{"google-chrome", "chromium"} {
		if _, err := os.Stat(filepath.Join(b.cfg.Home, ".config", dir, "NativeMessagingHosts", nativeHost)); err == nil {
			return true
		}
	}

	return false
}

// Ensure starts Chrome with the wake page when this user has no Chrome
// running. A Chrome already running is left alone: whether to wake it too is
// an open question in docs/04, and the first launch that needs its tools
// says so on the phone if it is asleep.
func (b *Browser) Ensure(ctx context.Context) error {
	if a := b.Check(ctx); !a.Available {
		return companion.Unavailable{Problem: a.Problem}
	}

	if b.running() {
		return nil
	}

	argv := append(append([]string(nil), b.cfg.Command...), WakeURL)
	if err := b.cfg.Start(ctx, b.cfg.Unit, argv); err != nil {
		return fmt.Errorf("starting Chrome on %s failed: %w", b.cfg.Machine, err)
	}

	return nil
}

// running reports whether this user has a Chrome running: a process named
// chrome, owned by this user. Chrome's helpers are named chrome too, and any
// one of them means the browser is up.
func (b *Browser) running() bool {
	entries, err := os.ReadDir(b.cfg.Proc)
	if err != nil {
		return false
	}

	uid := os.Getuid()

	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}

		comm, err := os.ReadFile(filepath.Join(b.cfg.Proc, e.Name(), "comm"))
		if err != nil || strings.TrimSpace(string(comm)) != "chrome" {
			continue
		}

		if owner(filepath.Join(b.cfg.Proc, e.Name())) == uid {
			return true
		}
	}

	return false
}
