package main

// The desk: a window pops up when a session starts, and one opens at desktop
// login when sessions are running (docs/04-drivers.md, "Seeing it at the
// desk"). Both run `agent-boot attach` in the default terminal. Neither is
// ever a reason for a launch to fail.

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/jroedel/agent-boot/business/domain/driver/runner"
	"github.com/jroedel/agent-boot/foundation/desktop"
)

// popupOnLaunch is whether a window pops up for each session started: it
// does unless the config says otherwise.
func (c config) popupOnLaunch() bool {
	return c.Desk.PopupOnLaunch == nil || *c.Desk.PopupOnLaunch
}

// attachArgv is the command line of `agent-boot attach` with args, naming the
// development config when there is one, so that a development copy's window
// shows the development sessions.
func attachArgv(configFlag string, args ...string) []string {
	exe, err := os.Executable()
	if err != nil {
		exe = "agent-boot"
	}

	argv := append([]string{exe, "attach"}, args...)

	if configFlag != "" {
		if abs, err := filepath.Abs(configFlag); err == nil {
			argv = append(argv, "--config", abs)
		}
	}

	return argv
}

// popup is the runner's OnStarted: a terminal window at the desk showing the
// session just started, when someone is logged into the desktop. When nobody
// is, nothing happens, and the window the login opens shows the session
// later (keepAutostart).
func popup(cfg config, configFlag string, log *slog.Logger) func(context.Context, runner.Result) {
	return func(ctx context.Context, res runner.Result) {
		if !cfg.popupOnLaunch() || !desktop.Active(ctx) {
			return
		}

		argv, err := desktop.TerminalArgv(cfg.Desk.DeskTerminal, attachArgv(configFlag, res.ID))
		if err == nil {
			err = desktop.Open(ctx, cfg.prefix()+"-desk-"+res.ID, argv)
		}

		if err != nil {
			log.Warn("couldn't open a window at the desk for the new session; it is running all the same", "session_id", res.SessionID, "err", err)
		}
	}
}

// openWindow is `agent-boot attach --new-window`, which the login entry
// runs: a terminal window showing the sessions, if any are running. With
// none, it does nothing, rather than open a window that says so.
func openWindow(ctx context.Context, cfg config, configFlag string, w wiring) error {
	if _, err := w.runner.AttachTarget(ctx, ""); err != nil {
		return nil
	}

	argv, err := desktop.TerminalArgv(cfg.Desk.DeskTerminal, attachArgv(configFlag))
	if err != nil {
		return err
	}

	return desktop.Open(ctx, cfg.prefix()+"-desk-login", argv)
}

// keepAutostart makes the login entry match autostart_attach. The service
// does this at every start, rather than the installer once, because an
// update never reruns the installer: a machine that updated into this
// version, or whose config changed, gets the entry all the same.
func keepAutostart(cfg config, configFlag string, log *slog.Logger) {
	entry := desktop.Autostart{
		Name:    cfg.prefix() + "-attach",
		Title:   "agent-boot sessions",
		Comment: "Shows the terminals of the coding agents agent-boot started, when any are running.",
		Exec:    attachArgv(configFlag, "--new-window"),
	}

	changed, err := desktop.Keep(entry, cfg.Desk.AutostartAttach)
	switch {
	case err != nil:
		log.Warn("couldn't update the desktop login entry", "autostart_attach", cfg.Desk.AutostartAttach, "err", err)
	case changed:
		log.Info("desktop login entry updated", "autostart_attach", cfg.Desk.AutostartAttach)
	}
}
