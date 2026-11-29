package main

// launch, resume, stop and attach: the runner's work, run by hand
// (docs/02-architecture.md, "Commands"). They run the same code a request
// from the phone will run, which is how the drivers are built and tested
// before eumaeus serves anything.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/jroedel/agent-boot/business/domain/driver"
	"github.com/jroedel/agent-boot/business/domain/driver/claudecode"
	"github.com/jroedel/agent-boot/business/domain/driver/runner"
	"github.com/jroedel/agent-boot/foundation/logger"
	"github.com/jroedel/agent-boot/foundation/paths"
	"github.com/jroedel/agent-boot/foundation/tmux"
)

// sessionFlags are the flags every session command takes.
type sessionFlags struct {
	fs     *flag.FlagSet
	config *string
}

func newSessionFlags(name string, stderr io.Writer) sessionFlags {
	fs := flag.NewFlagSet("agent-boot "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)

	return sessionFlags{fs: fs, config: fs.String("config", "", "use this config file instead of the installed one (development)")}
}

// parse reads flags before and after the positional arguments, so that
// `agent-boot launch . --trust` works as a person would type it.
func (f sessionFlags) parse(args []string) ([]string, error) {
	var positional []string

	for {
		if err := f.fs.Parse(args); err != nil {
			return nil, err
		}

		if f.fs.NArg() == 0 {
			return positional, nil
		}

		positional = append(positional, f.fs.Arg(0))
		args = f.fs.Args()[1:]
	}
}

// open loads the config and builds the runner. Log lines go to stderr, so
// that what the command prints on stdout is only its answer.
func (f sessionFlags) open(stderr io.Writer) (config, wiring, error) {
	dirs, err := resolveDirs(*f.config)
	if err != nil {
		return config{}, wiring{}, err
	}

	cfg, err := loadConfig(filepath.Join(dirs.Config, "config.toml"))
	if err != nil {
		return config{}, wiring{}, err
	}

	// Only warnings, unless the config asks for debug: a person at the
	// command line wants the answer, not the daemon's running commentary.
	level := max(cfg.level(), slog.LevelWarn)
	if cfg.LogLevel == "debug" {
		level = slog.LevelDebug
	}

	return cfg, wire(cfg, dirs, *f.config, logger.New(quiet{stderr}, level)), nil
}

func launchCommand(args []string, stdout, stderr io.Writer) int {
	f := newSessionFlags("launch", stderr)
	name := f.fs.String("name", "", "the session's name in the Claude app (default: the folder's name)")
	mode := f.fs.String("mode", "", "the permission mode (default: the config's default_permission_mode)")
	trust := f.fs.Bool("trust", false, "you trust this folder: answer the agent's trust prompt yes")
	withBrowser := f.fs.Bool("browser", false, "give the agent a Chrome window to drive, starting Chrome if it isn't running")
	prompt := f.fs.String("prompt", "", "the session's first message (quote it)")
	drv := f.fs.String("driver", claudecode.Name, "the agent to start")

	pos, err := f.parse(args)
	if err != nil {
		return flagFailure(err)
	}

	if len(pos) != 1 {
		fmt.Fprintln(stderr, "usage: agent-boot launch <folder> [--name <name>] [--mode <mode>] [--browser] [--prompt <text>] [--trust]")
		return 2
	}

	folder, err := filepath.Abs(pos[0])
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	_, w, err := f.open(stderr)
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := w.runner.Launch(ctx, runner.Launch{Driver: *drv, Folder: folder, Name: *name, PermissionMode: *mode, Companions: companionsFlag(*withBrowser), Prompt: *prompt, TrustFolder: *trust})

	return report(res, err, stdout, stderr)
}

func resumeCommand(args []string, stdout, stderr io.Writer) int {
	f := newSessionFlags("resume", stderr)
	name := f.fs.String("name", "", "the session's name in the Claude app (default: the folder's name)")
	mode := f.fs.String("mode", "", "the permission mode (default: the config's default_permission_mode)")
	trust := f.fs.Bool("trust", false, "you trust the session's folder: answer the agent's trust prompt yes")
	withBrowser := f.fs.Bool("browser", false, "give the agent a Chrome window to drive, starting Chrome if it isn't running")
	prompt := f.fs.String("prompt", "", "the session's next message (quote it)")
	drv := f.fs.String("driver", claudecode.Name, "the agent the session belongs to")

	pos, err := f.parse(args)
	if err != nil {
		return flagFailure(err)
	}

	if len(pos) != 1 {
		fmt.Fprintln(stderr, "usage: agent-boot resume <session-id> [--name <name>] [--mode <mode>] [--browser] [--prompt <text>] [--trust]")
		return 2
	}

	_, w, err := f.open(stderr)
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := w.runner.Resume(ctx, runner.Resume{Driver: *drv, SessionID: pos[0], Name: *name, PermissionMode: *mode, Companions: companionsFlag(*withBrowser), Prompt: *prompt, TrustFolder: *trust})

	return report(res, err, stdout, stderr)
}

// report prints a launch's or a resume's outcome for a person.
func report(res runner.Result, err error, stdout, stderr io.Writer) int {
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)

		if refused, ok := errors.AsType[driver.Refused](err); ok && refused.Code == "folder_not_trusted" {
			for _, fl := range refused.Flags {
				fmt.Fprintf(stderr, "  %-5s %s: %s\n", fl.Severity, fl.Code, fl.Message)
			}

			fmt.Fprintln(stderr, "If you trust it, run the same command again with --trust.")
		}

		return 1
	}

	fmt.Fprintf(stdout, "started %s in %s\n", res.Name, res.Folder)
	fmt.Fprintf(stdout, "  session  %s\n", res.SessionID)

	if res.URL != "" {
		fmt.Fprintf(stdout, "  open     %s\n", res.URL)
	}

	fmt.Fprintf(stdout, "  see it   agent-boot attach %q\n", res.Name)

	return 0
}

func stopCommand(args []string, stdout, stderr io.Writer) int {
	f := newSessionFlags("stop", stderr)

	pos, err := f.parse(args)
	if err != nil {
		return flagFailure(err)
	}

	if len(pos) != 1 {
		fmt.Fprintln(stderr, "usage: agent-boot stop <session-id or name>")
		return 2
	}

	_, w, err := f.open(stderr)
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	rec, err := w.runner.Stop(context.Background(), pos[0])
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	fmt.Fprintf(stdout, "stopped %s (%s)\n", rec.Name, rec.SessionID)

	return 0
}

// attachCommand replaces itself with tmux, attached to the sessions through
// a grouped session of its own (docs/04, "Seeing it at the desk"), so that
// the terminal it runs in becomes the sessions' terminal.
func attachCommand(args []string, stderr io.Writer) int {
	f := newSessionFlags("attach", stderr)
	newWindow := f.fs.Bool("new-window", false, "open the sessions in a new terminal window, if any are running (what desktop login runs)")

	pos, err := f.parse(args)
	if err != nil {
		return flagFailure(err)
	}

	if len(pos) > 1 {
		fmt.Fprintln(stderr, "usage: agent-boot attach [session name or ID]")
		return 2
	}

	cfg, w, err := f.open(stderr)
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	if *newWindow {
		if err := openWindow(context.Background(), cfg, *f.config, w); err != nil {
			fmt.Fprintln(stderr, "agent-boot:", err)
			return 1
		}

		return 0
	}

	key := ""
	if len(pos) == 1 {
		key = pos[0]
	}

	window, err := w.runner.AttachTarget(context.Background(), key)
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot: tmux isn't installed on this machine")
		return 1
	}

	srv := tmux.Server{Socket: runner.Socket(paths.Runtime(), cfg.prefix())}

	// Inside another tmux, tmux refuses to nest without this.
	env := slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, "TMUX=") })

	err = syscall.Exec(tmuxPath, srv.AttachArgs(tmuxPath, window), env)
	fmt.Fprintln(stderr, "agent-boot: starting tmux:", err)

	return 1
}

// companionsFlag is the companions --browser asks for.
func companionsFlag(browser bool) []string {
	if browser {
		return []string{"browser"}
	}

	return nil
}

func flagFailure(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}

	return 2
}
