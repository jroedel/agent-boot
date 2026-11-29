package main

// `agent-boot daemon`, as systemd runs it (docs/02-architecture.md, "The
// daemon loop"; docs/08, "The unit").
//
// Decide about the last update, read the config, answer /healthz on
// loopback, scan the inventory every few minutes, check for a newer release
// hourly, and, when eumaeus is on, talk to it (eumaeus.go).

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jroedel/agent-boot/app/sdk/health"
	"github.com/jroedel/agent-boot/foundation/logger"
	"github.com/jroedel/agent-boot/foundation/paths"
	"github.com/jroedel/agent-boot/foundation/web"
)

// shutdownGrace bounds how long /healthz is given to finish at shutdown.
const shutdownGrace = 3 * time.Second

// firstUpdateCheckAfter delays the first check after a start, so that a
// version on probation proves itself before it can be replaced again.
const firstUpdateCheckAfter = 2 * time.Minute

func daemonCommand(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent-boot daemon", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "use this config file, and a state directory beside it (development)")
	firstCheck := fs.Duration("first-update-check", firstUpdateCheckAfter, "how long after starting to make the first update check (the self-update test shortens it)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}

		return 2
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	err := daemon(ctx, *configPath, *firstCheck, stderr)

	switch {
	case errors.Is(err, errUpdated):
		return updateExitCode
	case err != nil:
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	return 0
}

func daemon(ctx context.Context, configPath string, firstCheck time.Duration, stderr io.Writer) error {
	// BEFORE the config, and that ordering is the entire mechanism
	// (sion-backup's daemonCmd). The failure this guards against is a release
	// for which loading the config or wiring the program doesn't work: it
	// passes the signature and the smoke test, which runs `version`, and then
	// fails here at every start. So what to do about the last update is
	// decided with nothing but this binary's path and a file beside it.
	startLog := logger.New(quiet{stderr}, slog.LevelInfo)

	u, wentBack := superviseLastUpdate(ctx, startLog)
	if wentBack {
		return errUpdated
	}

	dirs, err := resolveDirs(configPath)
	if err != nil {
		return err
	}

	cfg, err := loadConfig(filepath.Join(dirs.Config, "config.toml"))
	if err != nil {
		return err
	}

	log := logger.New(quiet{stderr}, cfg.level())
	log.Info("starting", "version", version, "key", keyWord(), "config", dirs.Config, "state", dirs.Data)

	if err := os.MkdirAll(dirs.Data, 0o700); err != nil {
		return fmt.Errorf("making the state directory: %w", err)
	}

	// /healthz on loopback, on a port the kernel picks, written down so that a
	// person (and `agent-boot status`, later) can find it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listening on loopback for /healthz: %w", err)
	}

	addr := ln.Addr().String()
	if err := os.WriteFile(filepath.Join(dirs.Data, "healthz.addr"), []byte(addr+"\n"), 0o600); err != nil {
		return fmt.Errorf("recording the /healthz address: %w", err)
	}

	mux := http.NewServeMux()
	mux.Handle("GET /healthz", health.Handler(version))

	// The server gets its own context, so that an update can stop it cleanly
	// before the exit that hands over to systemd.
	serveCtx, stopServing := context.WithCancel(ctx)
	defer stopServing()

	errs := make(chan error, 1)

	go func() { errs <- web.Serve(serveCtx, log, shutdownGrace, ln, mux) }()

	// Probation passes once this version has read its config, answered its
	// own /healthz, finished a first inventory scan and, when eumaeus is on,
	// made its first heartbeat (docs/08).
	if err := selfCheck(ctx, addr); err != nil {
		return fmt.Errorf("answering /healthz: %w", err)
	}

	keepAutostart(cfg, configPath, log)

	w := wire(cfg, dirs, configPath, log)
	inv := &scanner{cfg: w.scan, log: log}
	inv.scan(ctx)

	talk := &talker{cfg: cfg, dirs: dirs, w: w, inv: inv, log: log}
	status := newStatusFile(dirs.Data, talk, inv, log)
	talk.changed = status.write

	first := talk.first(ctx)
	status.write()

	if u != nil {
		u.Passed()
	}

	go talk.run(ctx, first)

	log.Info("ready", "healthz", "http://"+addr+"/healthz")

	updates := time.NewTimer(firstCheck)
	defer updates.Stop()

	scans := time.NewTicker(scanEvery)
	defer scans.Stop()

	statusTicks := time.NewTicker(statusEvery)
	defer statusTicks.Stop()

	updateFailures := 0

	for {
		select {
		case <-ctx.Done():
			log.Info("stopping")
			return <-errs
		case err := <-errs:
			return err
		case <-scans.C:
			inv.scan(ctx)
			status.write()
		case <-statusTicks.C:
			status.write()
		case <-updates.C:
			installed, err := checkForUpdate(ctx, log, u)
			if installed {
				// A request in progress finishes and reports first: the
				// sessions survive the restart, but its result wouldn't.
				// Holding the lock is enough; the lock is taken before a
				// claim, so nothing is half done, and the talker, possibly
				// waiting on it to claim the next one, ends with the process.
				talk.hold()

				stopServing()
				<-errs

				return errUpdated
			}

			if err != nil {
				updateFailures++
				log.Warn("checking for an update failed", "retry_in", nextUpdateCheck(updateFailures), "err", err)
			} else {
				updateFailures = 0
			}

			updates.Reset(nextUpdateCheck(updateFailures))
			status.updated(err, nextUpdateCheck(updateFailures))
		}
	}
}

// resolveDirs is where the config and the state live: the XDG directories,
// or, with --config, the config's own directory and a state directory beside
// it, so that a development copy never touches the real install's state.
func resolveDirs(configPath string) (paths.Dirs, error) {
	if configPath == "" {
		return paths.For("agent-boot")
	}

	abs, err := filepath.Abs(configPath)
	if err != nil {
		return paths.Dirs{}, err
	}

	dir := filepath.Dir(abs)
	if filepath.Base(abs) != "config.toml" {
		return paths.Dirs{}, fmt.Errorf("--config must name a file called config.toml, not %s", filepath.Base(abs))
	}

	return paths.Dirs{Config: dir, Data: filepath.Join(dir, "state")}, nil
}

// selfCheck asks this process's own /healthz, once.
func selfCheck(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/healthz", nil)
	if err != nil {
		return err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("it answered %s", resp.Status)
	}

	return nil
}
