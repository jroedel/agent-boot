// Package tmux drives one tmux server, on a socket of its own, as the
// terminals of the sessions agent-boot starts (docs/04-drivers.md, "The
// terminal layer").
//
// The socket is a path (tmux -S), not a name under /tmp (tmux -L), because
// the daemon's unit has a private /tmp: a server reached by name from the
// daemon would be a different server from the one a person attaches to.
//
// Every command is run with an argument list, never through a shell; a
// window's command is handed to tmux as separate arguments, which tmux runs
// directly rather than through a shell.
//
// This is a foundation leaf: it knows windows and panes, not agents.
package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// Session is the tmux session holding every window.
const Session = "agents"

// The size every window is created at. Changing the size of a running tmux
// 3.6 server crashed it in testing (docs/04), so it is never changed; an
// attached terminal resizes the windows it shows, as tmux always does.
const (
	width  = "200"
	height = "50"
)

// Server is one tmux server, named by its socket's path.
type Server struct {
	Socket string
}

// ServerArgs is the command that runs the server itself, in the foreground,
// as a systemd unit wants it: -D keeps it from forking, and also turns
// exit-empty off, so the server outlives its last window.
func (s Server) ServerArgs(tmuxPath string) []string {
	return []string{tmuxPath, "-D", "-S", s.Socket}
}

// Up reports whether the server answers.
func (s Server) Up(ctx context.Context) bool {
	_, err := s.run(ctx, "list-sessions", "-F", "#{session_name}")
	if err == nil {
		return true
	}

	// A server with no sessions answers "no sessions", and is up.
	return strings.Contains(err.Error(), "no sessions")
}

// Window is a window just made.
type Window struct {
	ID  string // tmux's @n, which stays the same for the window's life
	PID int    // the pane's process
}

// ErrUnsafeArgument is returned for an argument tmux would split into two
// commands: tmux treats an argument ending in ";" as the end of a command,
// even after "--", so such an argument could run a second tmux command.
// Callers pass validated values, and this is the last check.
var ErrUnsafeArgument = errors.New("an argument ends in a semicolon, which tmux would read as a second command")

// NewWindow opens a window named name, in dir, running argv, without
// switching to it, and makes the session first if there is none. A window
// whose command fails stays open, dead, so that what it printed can be read;
// one whose command exits cleanly closes.
func (s Server) NewWindow(ctx context.Context, name, dir string, argv []string) (Window, error) {
	for _, a := range append([]string{name, dir}, argv...) {
		if strings.HasSuffix(a, ";") {
			return Window{}, ErrUnsafeArgument
		}
	}

	// Set each time, because a server outlives any one agent-boot: keep a
	// failed window open to read, and pass focus changes on, which agents
	// such as Claude Code ask for.
	if _, err := s.run(ctx, "set-option", "-g", "-w", "remain-on-exit", "failed", ";", "set-option", "-g", "focus-events", "on"); err != nil {
		return Window{}, err
	}

	format := "#{window_id} #{pane_pid}"
	window := append([]string{"new-window", "-d", "-P", "-F", format, "-t", Session + ":", "-n", name, "-c", dir, "--"}, argv...)
	session := append([]string{"new-session", "-d", "-P", "-F", format, "-s", Session, "-x", width, "-y", height, "-n", name, "-c", dir, "--"}, argv...)

	var (
		out string
		err error
	)

	if s.HasSession(ctx) {
		out, err = s.run(ctx, window...)
	} else {
		out, err = s.run(ctx, session...)
		if err != nil && strings.Contains(err.Error(), "duplicate session") {
			// Someone else made it in between: a launch from the phone
			// and one typed at the desk at the same moment.
			out, err = s.run(ctx, window...)
		}
	}

	if err != nil {
		return Window{}, err
	}

	id, pid, _ := strings.Cut(strings.TrimSpace(out), " ")

	n, err := strconv.Atoi(pid)
	if err != nil || !strings.HasPrefix(id, "@") {
		return Window{}, fmt.Errorf("tmux said %q on making a window", out)
	}

	return Window{ID: id, PID: n}, nil
}

// Screen is what the window shows now, as text.
func (s Server) Screen(ctx context.Context, window string) (string, error) {
	return s.run(ctx, "capture-pane", "-p", "-t", window)
}

// Tail is the window's last lines, history included, with wrapped lines
// joined. A dead pane shows only tmux's "Pane is dead" on its screen, and
// what the command printed before it died is in the history.
func (s Server) Tail(ctx context.Context, window string, lines int) (string, error) {
	return s.run(ctx, "capture-pane", "-p", "-J", "-S", "-"+strconv.Itoa(lines), "-t", window)
}

// Send types keys into the window: tmux key names such as "Down" and
// "Enter".
func (s Server) Send(ctx context.Context, window string, keys ...string) error {
	_, err := s.run(ctx, append([]string{"send-keys", "-t", window}, keys...)...)
	return err
}

// State is what became of a window.
type State struct {
	Open   bool
	Dead   bool   // its command ended and the window was kept
	Status string // the exit status or signal, when dead
}

// WindowState reports whether a window is open and whether its command is
// still running.
func (s Server) WindowState(ctx context.Context, window string) State {
	out, err := s.run(ctx, "list-windows", "-t", Session, "-F", "#{window_id} #{pane_dead} #{pane_dead_status} #{pane_dead_signal}")
	if err != nil {
		return State{}
	}

	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != window {
			continue
		}

		st := State{Open: true, Dead: f[1] == "1"}

		switch {
		case len(f) > 3 && f[3] != "":
			st.Status = "signal " + f[3]
		case len(f) > 2:
			st.Status = "status " + f[2]
		}

		return st
	}

	return State{}
}

// Kill closes a window, whatever runs in it.
func (s Server) Kill(ctx context.Context, window string) error {
	_, err := s.run(ctx, "kill-window", "-t", window)
	return err
}

// HasSession reports whether the session holding the windows exists.
func (s Server) HasSession(ctx context.Context) bool {
	_, err := s.run(ctx, "has-session", "-t", Session)
	return err == nil
}

// AttachArgs is the command that shows the windows in a terminal: a grouped
// session of its own, removed when its terminal closes, so that every
// terminal on the screen shows its own window rather than all following the
// last selection (docs/04, "Seeing it at the desk").
func (s Server) AttachArgs(tmuxPath, window string) []string {
	args := []string{tmuxPath, "-S", s.Socket, "new-session", "-t", Session, ";", "set-option", "destroy-unattached", "on"}
	if window != "" {
		args = append(args, ";", "select-window", "-t", window)
	}

	return args
}

func (s Server) run(ctx context.Context, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, "tmux", append([]string{"-S", s.Socket}, args...)...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}

		return stdout.String(), fmt.Errorf("tmux %s: %s", args[0], msg)
	}

	return stdout.String(), nil
}
