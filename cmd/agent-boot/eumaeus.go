package main

// Talking to eumaeus (docs/05-eumaeus-api.md): `agent-boot enroll <code>`,
// the machine token, and the daemon's side of the conversation, which is on
// only when [eumaeus] enabled is set and this machine is enrolled.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jroedel/agent-boot/app/domain/requestapp"
	"github.com/jroedel/agent-boot/business/sdk/eumaeus"
	"github.com/jroedel/agent-boot/foundation/paths"
)

// tokenFile is the machine token's file in the state directory (docs/07,
// "Secrets on the machine").
const tokenFile = "machine-token"

// tokenCheckEvery is how often the daemon looks for a token when it has
// none, or only one eumaeus refused, so that `agent-boot enroll` takes
// effect within a minute without a restart.
const tokenCheckEvery = time.Minute

// probationHeartbeat bounds the heartbeat a new version makes before it
// passes probation, so an eumaeus that doesn't answer can't hold it there.
const probationHeartbeat = 15 * time.Second

func userAgent() string { return "agent-boot/" + version }

// checkEumaeus refuses an eumaeus_url that would send the token somewhere it
// shouldn't go: anything but https, except plain http to this machine itself,
// which is how eumaeus is run locally for development.
func (c config) checkEumaeus() error {
	if c.EumaeusURL == "" {
		if c.Eumaeus.Enabled {
			return errors.New("[eumaeus] enabled is on, but eumaeus_url is empty: set it to eumaeus's address")
		}

		return nil
	}

	u, err := url.Parse(c.EumaeusURL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("eumaeus_url %q is not an address like https://eumaeus.example.org", c.EumaeusURL)
	}

	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && loopback(u.Hostname()):
	default:
		return fmt.Errorf("eumaeus_url %q must start with https:// (plain http only to this machine itself)", c.EumaeusURL)
	}

	if u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return fmt.Errorf("eumaeus_url %q should be just the address, with nothing after it", c.EumaeusURL)
	}

	return nil
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}

	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}

// readToken is the machine token, or "" when there is none.
func readToken(dirs paths.Dirs) string {
	b, err := os.ReadFile(filepath.Join(dirs.Data, tokenFile))
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(b))
}

// writeToken stores the token readable only by this user.
func writeToken(dirs paths.Dirs, token string) error {
	return writePrivate(dirs.Data, tokenFile, []byte(token+"\n"))
}

// writePrivate writes a file in dir readable only by this user, replacing it
// whole, so that a reader never sees half of one.
func writePrivate(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	f, err := os.CreateTemp(dir, name+".*")
	if err != nil {
		return err
	}

	defer os.Remove(f.Name())

	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}

	if err := f.Close(); err != nil {
		return err
	}

	// CreateTemp makes the file 0600 already; said again, because for the
	// token it is the whole of its protection.
	if err := os.Chmod(f.Name(), 0o600); err != nil {
		return err
	}

	return os.Rename(f.Name(), filepath.Join(dir, name))
}

// enrollCommand is `agent-boot enroll <code>`: it trades the one-time code
// issued on eumaeus's /workbench/ page for this machine's token.
func enrollCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent-boot enroll", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "use this config file instead of the installed one (development)")

	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: agent-boot enroll [--config file] <code>")
		fmt.Fprintln(stderr, "The code is issued on eumaeus's Workbench page, naming this computer.")
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}

		return 2
	}

	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}

	dirs, err := resolveDirs(*configPath)
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	cfgFile := filepath.Join(dirs.Config, "config.toml")

	cfg, err := loadConfig(cfgFile)
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	if cfg.EumaeusURL == "" {
		fmt.Fprintf(stderr, "agent-boot: eumaeus_url isn't set in %s; set it to eumaeus's address first\n", cfgFile)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	claim, err := eumaeus.Claim(ctx, cfg.EumaeusURL, userAgent(), fs.Arg(0), version, nil)
	if err != nil {
		if e, ok := errors.AsType[eumaeus.StatusError](err); ok {
			fmt.Fprintln(stderr, "agent-boot: eumaeus says:", e.Message)
		} else {
			fmt.Fprintln(stderr, "agent-boot: enrolling failed:", err)
		}

		return 1
	}

	replaced := readToken(dirs) != ""

	if err := writeToken(dirs, claim.MachineToken); err != nil {
		fmt.Fprintln(stderr, "agent-boot: eumaeus enrolled this computer, but the token couldn't be saved, so issue another code and try again:", err)
		return 1
	}

	fmt.Fprintf(stdout, "Enrolled as %q on %s.\n", claim.Machine.Name, cfg.EumaeusURL)

	if replaced {
		fmt.Fprintln(stdout, "This replaced the token this computer had before.")
	}

	if cfg.Eumaeus.Enabled {
		fmt.Fprintln(stdout, "The running service starts talking to eumaeus within a minute.")
	} else {
		fmt.Fprintf(stdout, "Turn it on: set enabled = true under [eumaeus] in %s, then systemctl --user restart agent-boot.\n", cfgFile)
	}

	return 0
}

// talker runs the daemon's side of the conversation with eumaeus.
type talker struct {
	cfg  config
	dirs paths.Dirs
	w    wiring
	inv  *scanner
	log  *slog.Logger

	// busy is held while a request is being done, so that an update waits
	// for the result to be sent before the daemon exits.
	busy sync.Mutex

	// changed is told when the conversation's stats change (statusFile).
	changed func()

	mu      sync.Mutex
	current *requestapp.App
	refused bool // the current token was refused
}

// Where the conversation stands, for `agent-boot status`.
const (
	eumaeusOff         = "off"
	eumaeusNotEnrolled = "not_enrolled"
	eumaeusRetired     = "retired"
	eumaeusOn          = "on"
)

// state is where the conversation stands, and its stats when there is one.
func (t *talker) state() (string, *requestapp.Stats) {
	if !t.cfg.Eumaeus.Enabled {
		return eumaeusOff, nil
	}

	t.mu.Lock()
	app, refused := t.current, t.refused
	t.mu.Unlock()

	switch {
	case refused:
		return eumaeusRetired, nil
	case app == nil:
		return eumaeusNotEnrolled, nil
	}

	s := app.Stats()

	return eumaeusOn, &s
}

func (t *talker) setCurrent(app *requestapp.App, refused bool) {
	t.mu.Lock()
	t.current, t.refused = app, refused
	t.mu.Unlock()

	t.notify()
}

func (t *talker) notify() {
	if t.changed != nil {
		t.changed()
	}
}

// app makes the conversation for a token.
func (t *talker) app(token string) *requestapp.App {
	return requestapp.New(requestapp.Config{
		Machine:         t.w.machine,
		Client:          eumaeus.New(t.cfg.EumaeusURL, token, userAgent(), nil),
		Runner:          t.w.runner,
		Inventory:       t.inv.report,
		SessionsChanged: t.inv.sessionsChanged,
		Log:             t.log.With("eumaeus", t.cfg.EumaeusURL),
		Busy:            &t.busy,
		Changed:         t.notify,
	})
}

// first is the conversation the daemon starts with, after one heartbeat,
// or nil when eumaeus is off or this machine isn't enrolled. The heartbeat
// is part of probation (docs/08): whatever eumaeus answers, the client code
// of the new version has run once before it is kept. An eumaeus that is down
// doesn't fail it, or an outage would roll back every machine.
func (t *talker) first(ctx context.Context) *requestapp.App {
	if !t.cfg.Eumaeus.Enabled {
		return nil
	}

	token := readToken(t.dirs)
	if token == "" {
		t.log.Warn("eumaeus is on, but this machine isn't enrolled: issue a code on the Workbench page and run agent-boot enroll <code>")
		return nil
	}

	app := t.app(token)

	ctx, cancel := context.WithTimeout(ctx, probationHeartbeat)
	defer cancel()

	if err := app.Heartbeat(ctx); err != nil && !errors.Is(err, eumaeus.ErrUnauthorized) {
		t.log.Warn("eumaeus didn't answer the first heartbeat; carrying on, and asking again", "err", err)
	}

	return app
}

// run talks to eumaeus until ctx ends. Without a token, or with one eumaeus
// refused, it looks for a new one every minute, which is what enrolling
// again writes.
func (t *talker) run(ctx context.Context, app *requestapp.App) {
	if !t.cfg.Eumaeus.Enabled {
		return
	}

	token := readToken(t.dirs)

	var refused string

	for {
		if app == nil {
			token = readToken(t.dirs)
			if token == "" || token == refused {
				select {
				case <-ctx.Done():
					return
				case <-time.After(tokenCheckEvery):
				}

				continue
			}

			app = t.app(token)
		}

		t.setCurrent(app, false)

		err := app.Run(ctx)
		if ctx.Err() != nil {
			return
		}

		if errors.Is(err, requestapp.ErrRetired) {
			t.log.Error(err.Error())
			refused = token
			t.setCurrent(nil, true)
		}

		app = nil
	}
}

// hold waits for a request in progress to finish and keeps another from
// starting, before the daemon exits into a new version.
func (t *talker) hold() { t.busy.Lock() }
