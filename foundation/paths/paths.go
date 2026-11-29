// Package paths resolves where this program keeps things: its settings, its
// state (the machine token, the lock, the record of sessions it started), and
// the program itself.
//
//	settings        $XDG_CONFIG_HOME/<app>   or ~/.config/<app>
//	state           $XDG_DATA_HOME/<app>     or ~/.local/share/<app>
//	the program     ~/.local/bin
//
// docs/02-architecture.md, "Where files live", is the reasoning. The program
// lives where its own user can write, so that it can replace itself when it
// updates, without asking for an administrator (sion-backup#69 is what
// happened when it didn't).
//
// No default path resolves inside the source tree: this repository is public,
// and a machine token in it would be one `git add -A` away from GitHub.
//
// Linux only, like the program. reconcile-checks, where this came from, also
// resolves the Windows folders; that half was left behind.
//
// This is a foundation leaf: it knows about directories, not about agents.
package paths

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
)

// Dirs is the resolved set of locations.
type Dirs struct {
	Config  string // the directory holding config.toml
	Data    string // the machine token, the lock, the started-sessions record
	Install string // where the program lives, and replaces itself
}

// For resolves the directories for app.
func For(app string) (Dirs, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Dirs{}, fmt.Errorf("paths: there is no home directory: %w", err)
	}

	config := cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config"))
	data := cmp.Or(os.Getenv("XDG_DATA_HOME"), filepath.Join(home, ".local", "share"))

	return Dirs{
		Config:  filepath.Join(config, app),
		Data:    filepath.Join(data, app),
		Install: filepath.Join(home, ".local", "bin"),
	}, nil
}
