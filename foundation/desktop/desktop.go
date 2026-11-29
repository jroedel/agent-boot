// Package desktop opens windows on the user's graphical desktop, when there
// is one: a command in the user's default terminal, and an entry that runs
// at desktop login (docs/04-drivers.md, "Seeing it at the desk").
//
// Windows are started by the user's systemd manager, as transient units,
// never as children of the caller. The manager is where the desktop put
// DISPLAY and WAYLAND_DISPLAY when it started, and a window started there
// belongs to neither the caller nor anything the caller started, so closing
// it ends only the window.
//
// This is a foundation leaf: it knows terminals and desktops, not agents.
package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jroedel/agent-boot/foundation/systemd"
)

// Active reports whether this user is logged into a graphical desktop: the
// desktop starts graphical-session.target in the user's manager when it
// starts, and stops it at logout.
func Active(ctx context.Context) bool {
	return systemd.IsActive(ctx, "graphical-session.target")
}

// ErrNoTerminal is returned when no terminal can be found.
var ErrNoTerminal = errors.New("no terminal to open: install xdg-terminal-exec, or set desk_terminal in the config")

// TerminalArgv is the command that runs argv in a new terminal window.
//
// The default is xdg-terminal-exec, the freedesktop way to say "the user's
// preferred terminal", which GNOME's own default-terminal setting also
// follows. Without it, Debian's x-terminal-emulator, which takes the command
// after -e. override, when set, is a terminal's own command line that ends
// where the command to run goes, such as ["ptyxis", "--new-window", "--"].
func TerminalArgv(override, argv []string) ([]string, error) {
	if len(override) > 0 {
		return append(append([]string(nil), override...), argv...), nil
	}

	if p, err := exec.LookPath("xdg-terminal-exec"); err == nil {
		return append([]string{p}, argv...), nil
	}

	if p, err := exec.LookPath("x-terminal-emulator"); err == nil {
		return append([]string{p, "-e"}, argv...), nil
	}

	return nil, ErrNoTerminal
}

// Open runs argv, a terminal's command line, as a transient unit named unit
// in the user's manager.
func Open(ctx context.Context, unit string, argv []string) error {
	return systemd.StartTransient(ctx, unit, []string{"Description=a terminal window on the desk"}, argv)
}

// Autostart is an entry in ~/.config/autostart: a program the desktop runs
// once at each login.
type Autostart struct {
	Name    string   // the file's name, without .desktop
	Title   string   // what the desktop's settings call it
	Comment string   // one sentence on what it does
	Exec    []string // the command; each part is quoted for the desktop file
}

// Dir is the user's autostart directory.
func Dir() (string, error) {
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}

		config = filepath.Join(home, ".config")
	}

	return filepath.Join(config, "autostart"), nil
}

// Content is the desktop file for a.
func (a Autostart) Content() string {
	quoted := make([]string, len(a.Exec))
	for i, part := range a.Exec {
		quoted[i] = quote(part)
	}

	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=%s
Comment=%s
Exec=%s
NoDisplay=true
X-GNOME-Autostart-enabled=true
`, a.Title, a.Comment, strings.Join(quoted, " "))
}

// quote quotes one argument of a desktop file's Exec line, as the Desktop
// Entry Specification says, so that the desktop reads it as one argument
// with no shell involved. Inside double quotes, ", `, $ and \ take a
// backslash; then, because the whole value is a string whose own escaping
// is undone first, every backslash is doubled. A percent sign starts a field
// code, so a literal one is written %%.
func quote(s string) string {
	s = strings.ReplaceAll(s, "%", "%%")

	if s != "" && !strings.ContainsAny(s, " \t\n\"'\\><~|&;$*?#()`=") {
		return s
	}

	var b strings.Builder

	for _, c := range s {
		if strings.ContainsRune("\"`$\\", c) {
			b.WriteByte('\\')
		}

		b.WriteRune(c)
	}

	return `"` + strings.ReplaceAll(b.String(), `\`, `\\`) + `"`
}

// Keep writes a's desktop file when want is true and removes it when want
// is false, and reports whether it changed anything. A file a person has
// edited is replaced: it is ours, named for us, and the config is what says
// whether it should exist.
func Keep(a Autostart, want bool) (bool, error) {
	dir, err := Dir()
	if err != nil {
		return false, err
	}

	path := filepath.Join(dir, a.Name+".desktop")

	if !want {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}

		return err == nil, err
	}

	content := a.Content()
	if b, err := os.ReadFile(path); err == nil && string(b) == content {
		return false, nil
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return false, err
	}

	return true, os.Rename(tmp, path)
}
