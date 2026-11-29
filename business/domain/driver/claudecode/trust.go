package claudecode

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jroedel/agent-boot/business/domain/driver"
)

// trustCache keeps the trusted folders read from ~/.claude.json, and the
// file's modification time, so that a scan of sixty folders reads the file
// once, and not again until Claude Code changes it.
type trustCache struct {
	mtime   time.Time
	trusted map[string]bool
}

// claudeJSON is the part of ~/.claude.json read here.
type claudeJSON struct {
	Projects map[string]struct {
		HasTrustDialogAccepted bool `json:"hasTrustDialogAccepted"`
	} `json:"projects"`
}

// FolderTrust reports whether Claude Code will start in folder without its
// trust prompt (docs/04, "Folder trust"). It reads ~/.claude.json and never
// writes it: every running Claude Code process writes that file, and editing
// it from outside would race them.
//
// A folder counts as trusted when it, or a folder above it, was accepted.
// That is how the trust prompt behaves in a subfolder of a trusted project;
// if Claude Code ever disagrees, the runner still recognises the prompt on
// the screen and fails the launch the same way.
func (d *Driver) FolderTrust(folder string) driver.Trust {
	trusted := d.trusted()

	for dir := filepath.Clean(folder); ; dir = filepath.Dir(dir) {
		if trusted[dir] {
			return driver.Trusted
		}

		if parent := filepath.Dir(dir); parent == dir {
			return driver.NotTrusted
		}
	}
}

func (d *Driver) trusted() map[string]bool {
	path := filepath.Join(d.cfg.Home, ".claude.json")

	info, err := os.Stat(path)
	if err != nil {
		return nil
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.trust.trusted != nil && info.ModTime().Equal(d.trust.mtime) {
		return d.trust.trusted
	}

	b, err := os.ReadFile(path)
	if err != nil {
		return d.trust.trusted
	}

	var cj claudeJSON
	if json.Unmarshal(b, &cj) != nil {
		// Half written by a running Claude Code, probably: keep what was
		// read last time rather than calling everything untrusted.
		return d.trust.trusted
	}

	trusted := make(map[string]bool, len(cj.Projects))
	for p, v := range cj.Projects {
		if v.HasTrustDialogAccepted {
			trusted[filepath.Clean(p)] = true
		}
	}

	d.trust = trustCache{mtime: info.ModTime(), trusted: trusted}

	return trusted
}

// FolderFlags are Claude Code's own safety checks on folder (docs/03,
// "Safety checks"): whether it is trusted, and whether its project settings
// run code when a session starts, which is the reason the trust prompt
// exists.
func (d *Driver) FolderFlags(folder string) []driver.Flag {
	var flags []driver.Flag

	if d.FolderTrust(folder) == driver.NotTrusted {
		flags = append(flags, driver.Flag{
			Code: "not_trusted", Source: Name, Severity: driver.Info,
			Message: "Claude Code hasn't been told to trust this folder, so a first launch here asks you first.",
		})
	}

	if runs := runsCode(folder); len(runs) > 0 {
		flags = append(flags, driver.Flag{
			Code: "agent_config_runs_code", Source: Name, Severity: driver.Warn,
			Message: fmt.Sprintf("%s, which run as soon as a session starts here.", strings.Join(runs, "; ")),
		})
	}

	return flags
}

// runsCode lists the project settings in folder that run commands or start
// servers when a Claude Code session starts: hooks in .claude/settings.json
// or settings.local.json, and servers in .mcp.json.
func runsCode(folder string) []string {
	var found []string

	for _, name := range []string{"settings.json", "settings.local.json"} {
		var s struct {
			Hooks map[string]json.RawMessage `json:"hooks"`
		}

		if readJSON(filepath.Join(folder, ".claude", name), &s) && len(s.Hooks) > 0 {
			found = append(found, fmt.Sprintf(".claude/%s defines hooks", name))
		}
	}

	var mcp struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}

	if readJSON(filepath.Join(folder, ".mcp.json"), &mcp) && len(mcp.Servers) > 0 {
		found = append(found, fmt.Sprintf(".mcp.json starts %d MCP server(s)", len(mcp.Servers)))
	}

	return found
}

func readJSON(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}
