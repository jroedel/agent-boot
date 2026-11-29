// Package systemd talks to the user's own systemd manager and to logind,
// through their command-line tools: systemctl --user and loginctl.
//
// The tools rather than D-Bus, deliberately. They are on every machine this
// runs on, they say what went wrong in words a person can act on, and the few
// calls made here (at install, uninstall, and later to start a session's
// scope) are not worth a D-Bus dependency.
//
// Every command is run with an argument list, never through a shell.
//
// This is a foundation leaf: it knows units and users, not agents.
package systemd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// ErrNoUserManager is returned when there is no user systemd manager to talk
// to: in a container, or over a login that never started one.
var ErrNoUserManager = errors.New("there is no systemd user manager to talk to (systemctl --user doesn't answer)")

// User runs systemctl --user with args and returns what it printed.
func User(ctx context.Context, args ...string) (string, error) {
	return run(ctx, "systemctl", append([]string{"--user"}, args...)...)
}

// Available reports whether the user's systemd manager answers. A manager
// that answers "degraded" (some unit failed) is still a manager.
func Available(ctx context.Context) error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return ErrNoUserManager
	}

	out, _ := run(ctx, "systemctl", "--user", "is-system-running")

	switch strings.TrimSpace(out) {
	case "running", "degraded", "starting", "initializing", "maintenance":
		return nil
	default:
		return ErrNoUserManager
	}
}

// Linger reports whether systemd keeps user's manager running when they are
// not logged in.
func Linger(ctx context.Context, user string) (bool, error) {
	out, err := run(ctx, "loginctl", "show-user", user, "--property=Linger", "--value")
	if err != nil {
		return false, err
	}

	return strings.TrimSpace(out) == "yes", nil
}

// EnableLinger asks logind to keep user's manager running when they are not
// logged in. polkit decides whether a user may do this for themselves
// (org.freedesktop.login1.set-self-linger); when it refuses, an administrator
// has to run `sudo loginctl enable-linger <user>`.
func EnableLinger(ctx context.Context, user string) error {
	_, err := run(ctx, "loginctl", "enable-linger", user)
	return err
}

// run runs name with args and returns its standard output. A failure carries
// what the command said on standard error, which is usually the useful part.
func run(ctx context.Context, name string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}

		return stdout.String(), fmt.Errorf("%s %s: %s", name, strings.Join(args, " "), msg)
	}

	return stdout.String(), nil
}
