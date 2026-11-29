// Package systemd talks to the user's own systemd manager and to logind,
// through their command-line tools: systemctl --user and loginctl.
//
// The tools rather than D-Bus, deliberately. They are on every machine this
// runs on, they say what went wrong in words a person can act on, and the few
// calls made here (at install, at uninstall, and around starting and stopping
// a session) are not worth a D-Bus dependency.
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

// IsActive reports whether unit is active in the user's manager.
func IsActive(ctx context.Context, unit string) bool {
	out, _ := User(ctx, "is-active", unit)
	return strings.TrimSpace(out) == "active"
}

// Stop stops unit in the user's manager. For a scope, that ends every
// process in it: SIGTERM, then SIGKILL after the stop timeout.
func Stop(ctx context.Context, unit string) error {
	_, err := User(ctx, "stop", unit)
	return err
}

// StartTransient starts argv as a transient service named unit, with the
// given properties (KEY=VALUE), in the user's manager rather than as a child
// of this process, so that it outlives this process. --collect unloads it
// once it has stopped, even after a failure.
func StartTransient(ctx context.Context, unit string, props []string, argv []string) error {
	args := []string{"--user", "--quiet", "--collect", "--unit=" + unit}
	for _, p := range props {
		args = append(args, "--property="+p)
	}

	_, err := run(ctx, "systemd-run", append(append(args, "--"), argv...)...)

	return err
}

// ScopeArgs is the command that runs argv in a transient scope named unit,
// systemdRun being the path to systemd-run. The command runs in the
// foreground, keeping the caller's terminal, but in a cgroup of its own, so
// that stopping the scope ends exactly argv's process tree
// (docs/02-architecture.md, "Process model"). systemd-run execs argv in its
// own process, so the caller's PID for it is argv's PID.
func ScopeArgs(systemdRun, unit string, argv []string) []string {
	return append([]string{systemdRun, "--user", "--scope", "--quiet", "--collect", "--unit=" + unit, "--"}, argv...)
}
