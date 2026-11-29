// Package claudecode is the Claude Code driver (docs/04-drivers.md, "The
// Claude Code driver"): it discovers sessions, reads folder trust, says how
// to launch and resume a session, and tells when one has come up.
//
// Everything it knows comes from Claude Code's own files under ~/.claude,
// which are not a documented interface. So all of that knowledge is in this
// one package, tested against hand-written copies of those files, and a
// change in Claude Code should break exactly this package's tests
// (docs/03-inventory.md, "Sessions").
//
// It reads, and never writes, anything of Claude Code's.
package claudecode

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jroedel/agent-boot/business/domain/driver"
)

// Name is this driver's name.
const Name = "claude-code"

// Config is what the driver needs.
type Config struct {
	// Home is the home directory holding .claude and .claude.json. Tests
	// point it at a directory of their own.
	Home string

	// Proc is where processes are looked up, /proc by default.
	Proc string

	// ResumableMaxAge leaves out resumable sessions older than this.
	ResumableMaxAge time.Duration

	// SendTitles reports session titles; false leaves them out
	// (docs/03, "What never leaves the machine").
	SendTitles bool

	// PermissionModes are the modes this machine allows (docs/04).
	PermissionModes []string

	// OpeningPrompt reports that a request from the phone may carry an
	// opening prompt (allow_opening_prompt), so that eumaeus can refuse one
	// before queueing it for a machine that wouldn't take it.
	OpeningPrompt bool

	// StartedByAgentBoot says whether agent-boot started a session. Nil
	// until the runner exists.
	StartedByAgentBoot func(sessionID string) bool

	// Now is the clock; time.Now by default.
	Now func() time.Time
}

// Driver is the Claude Code driver.
type Driver struct {
	cfg Config

	mu      sync.Mutex
	trust   trustCache
	version versionCache
}

// New makes the driver.
func New(cfg Config) *Driver {
	if cfg.Home == "" {
		cfg.Home, _ = os.UserHomeDir()
	}

	if cfg.Proc == "" {
		cfg.Proc = "/proc"
	}

	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	return &Driver{cfg: cfg}
}

// Name is "claude-code".
func (d *Driver) Name() string { return Name }

// versionCache keeps `claude --version`, and the permission modes from
// `claude --help`, for an hour: each starts a Node process, and the answers
// change when Claude Code updates, not per scan.
type versionCache struct {
	at      time.Time
	version string
	modes   []string
	found   bool
}

// Check reports whether Claude Code is installed and its version.
func (d *Driver) Check(ctx context.Context) driver.Capabilities {
	caps := driver.Capabilities{
		PermissionModes: d.cfg.PermissionModes,
		CanResume:       true,
		Companions:      d.Companions(),
		OpeningPrompt:   d.cfg.OpeningPrompt,
	}

	path, ok := d.claudePath()
	if !ok {
		caps.Problem = "Claude Code isn't installed (or isn't on the service's PATH)."
		return caps
	}

	caps.Installed = true

	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.version.found || d.cfg.Now().Sub(d.version.at) > time.Hour {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()

		out, err := exec.CommandContext(ctx, path, "--version").Output()
		d.version = versionCache{at: d.cfg.Now(), found: err == nil}

		if err == nil {
			// "2.1.332 (Claude Code)"
			d.version.version = strings.Fields(string(out) + " ")[0]
		}

		if help, err := exec.CommandContext(ctx, path, "--help").Output(); err == nil {
			d.version.modes = modesFrom(string(help))
		}
	}

	caps.Version = d.version.version

	return caps
}

func (d *Driver) claudeDir() string { return filepath.Join(d.cfg.Home, ".claude") }
