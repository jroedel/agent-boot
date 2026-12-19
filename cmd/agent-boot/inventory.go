package main

// The inventory: `agent-boot inventory` prints what would be reported, and
// the daemon scans at start and every few minutes (docs/03-inventory.md).
// When eumaeus is on, the daemon also sends it (eumaeus.go).

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jroedel/agent-boot/business/domain/companion"
	"github.com/jroedel/agent-boot/business/domain/companion/browser"
	"github.com/jroedel/agent-boot/business/domain/driver"
	"github.com/jroedel/agent-boot/business/domain/driver/claudecode"
	"github.com/jroedel/agent-boot/business/domain/driver/runner"
	"github.com/jroedel/agent-boot/business/domain/inventory/inventorybus"
	"github.com/jroedel/agent-boot/foundation/desktop"
	"github.com/jroedel/agent-boot/foundation/paths"
	"github.com/jroedel/agent-boot/foundation/systemd"
)

// scanEvery is how often the daemon scans (docs/03, "Searching").
const scanEvery = 5 * time.Minute

// wiring is the inventory and the runner, built from the config. They are
// built together because each needs the other: the runner launches only in
// a folder the inventory lists, and the inventory marks the sessions the
// runner started.
type wiring struct {
	machine string
	scan    inventorybus.Config
	runner  *runner.Runner
}

// configFlag is the --config the command was given, "" for the installed
// config.
func wire(cfg config, dirs paths.Dirs, configFlag string, log *slog.Logger) wiring {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	home, _ := os.UserHomeDir()

	name := cfg.MachineName
	if name == "" {
		name, _ = os.Hostname()
	}

	w := wiring{machine: name}

	started := func(id string) bool { return w.runner != nil && w.runner.StartedSession(id) }

	var drivers []driver.Driver

	policies := map[string]runner.Policy{}

	if cfg.claudeEnabled() {
		age, _ := parseAge(cfg.Drivers.ClaudeCode.ResumableMaxAge) // checked when the config was loaded

		cc := claudecode.New(claudecode.Config{
			Home:               home,
			ResumableMaxAge:    age,
			SendTitles:         cfg.sendTitles(),
			PermissionModes:    cfg.allowedModes(),
			DefaultMode:        cfg.defaultMode(),
			OpeningPrompt:      cfg.allowOpeningPrompt(),
			StartedByAgentBoot: started,
		})

		drivers = append(drivers, cc)
		policies[claudecode.Name] = runner.Policy{
			Driver:              cc,
			Title:               "Claude Code",
			AllowedModes:        cfg.allowedModes(),
			DefaultMode:         cfg.defaultMode(),
			AllowTrustFromPhone: cfg.allowTrustFromPhone(),
			AllowOpeningPrompt:  cfg.allowOpeningPrompt(),
		}
	}

	companions := map[string]companion.Companion{}

	if cfg.Companions.Browser.Enabled {
		companions[browser.Name] = browser.New(browser.Config{
			Machine: name,
			Command: cfg.Companions.Browser.BrowserCommand,
			Unit:    cfg.prefix() + "-browser",
			Home:    home,
			Desktop: desktop.Active,
			Start: func(ctx context.Context, unit string, argv []string) error {
				// The user's manager starts Chrome, so it belongs to neither
				// agent-boot nor the session, and outlives both (docs/04).
				return systemd.StartTransient(ctx, unit, []string{"Description=Chrome, opened for a coding agent"}, argv)
			},
		})
	}

	w.scan = inventorybus.Config{
		Machine:    inventorybus.Machine{Name: name, OS: runtime.GOOS, Arch: runtime.GOARCH, AgentBootVersion: version},
		SendTitles: cfg.sendTitles(),
		Roots:      cfg.Roots,
		MaxDepth:   cfg.MaxDepth,
		Exclude:    cfg.Exclude,
		Include:    cfg.Include,
		Home:       home,
		Drivers:    drivers,
	}

	for _, c := range companions {
		w.scan.Companions = append(w.scan.Companions, c)
	}

	roots := make([]string, 0, len(cfg.Roots))
	for _, r := range cfg.Roots {
		if rest, ok := strings.CutPrefix(r, "~/"); ok {
			r = filepath.Join(home, rest)
		}

		roots = append(roots, r)
	}

	w.runner = runner.New(runner.Config{
		Machine:    name,
		Prefix:     cfg.prefix(),
		StateDir:   dirs.Data,
		RuntimeDir: paths.Runtime(),
		Roots:      roots,
		Drivers:    policies,
		Companions: companions,
		Log:        log,
		OnStarted:  popup(cfg, configFlag, log),
		Folders: func(ctx context.Context) ([]runner.Folder, error) {
			snap, err := inventorybus.Scan(ctx, w.scan, time.Now())
			if err != nil {
				return nil, err
			}

			folders := make([]runner.Folder, 0, len(snap.Folders))
			for _, f := range snap.Folders {
				folders = append(folders, runner.Folder{Path: f.Path, Flags: f.Flags})
			}

			return folders, nil
		},
	})

	return w
}

// inventoryCommand is `agent-boot inventory`: the snapshot, as JSON, without
// sending it.
func inventoryCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent-boot inventory", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "use this config file instead of the installed one (development)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}

		return 2
	}

	dirs, err := resolveDirs(*configPath)
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	cfg, err := loadConfig(dirs.Config + "/config.toml")
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	snap, err := inventorybus.Scan(context.Background(), wire(cfg, dirs, *configPath, nil).scan, time.Now())
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")

	if err := enc.Encode(snap); err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	return 0
}

// scanner runs the daemon's scans and remembers the last one. The daemon's
// loop and the eumaeus conversation both use it, so it takes a lock.
type scanner struct {
	cfg  inventorybus.Config
	log  *slog.Logger
	mu   sync.Mutex
	last inventorybus.Snapshot

	// running is what inventorybus.Running said when last was taken. It is
	// kept from the drivers' own answer rather than read off the snapshot,
	// which may have trimmed a session to fit eumaeus's limits: a session
	// missing from the snapshot would then look new at every poll, and
	// every poll would scan.
	running []string
}

// sessionsChanged reports whether a session has started or ended since the
// last scan, by asking only which sessions are running (docs/03-inventory.md,
// "Searching"). The eumaeus conversation asks it with every request poll,
// and a scan follows when it says yes. It never scans itself. A driver that
// can't answer reads as no change: the scan every few minutes still runs.
func (s *scanner) sessionsChanged(ctx context.Context) bool {
	now, err := inventorybus.Running(ctx, s.cfg)
	if err != nil {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return !slices.Equal(now, s.running)
}

// counts is the last scan's numbers, for `agent-boot status`.
func (s *scanner) counts() inventoryStatus {
	s.mu.Lock()
	defer s.mu.Unlock()

	st := inventoryStatus{Folders: len(s.last.Folders), ScannedAt: s.last.GeneratedAt}

	for _, x := range s.last.Sessions {
		switch x.State {
		case driver.Running:
			st.Running++
		case driver.Resumable:
			st.Resumable++
		}
	}

	if s.last.Omitted != nil {
		st.Omitted = s.last.Omitted.Sessions + s.last.Omitted.Folders
	}

	return st
}

// report is the inventory as eumaeus takes it, and its hash: the last scan,
// or a new one when fresh is asked for or there has been none.
func (s *scanner) report(ctx context.Context, fresh bool) ([]byte, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if fresh || s.last.Hash == "" {
		s.scanLocked(ctx)
	}

	if s.last.Hash == "" {
		return nil, "", errors.New("there is no inventory yet")
	}

	b, err := json.Marshal(s.last)

	return b, s.last.Hash, err
}

// scan scans once and logs a line when the snapshot changed.
func (s *scanner) scan(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.scanLocked(ctx)
}

func (s *scanner) scanLocked(ctx context.Context) {
	// Taken before the scan, so that a session that ends during it is
	// noticed at the next poll rather than missed.
	ids, idsErr := inventorybus.Running(ctx, s.cfg)

	snap, err := inventorybus.Scan(ctx, s.cfg, time.Now())
	if err != nil {
		s.log.Warn("scanning the inventory failed", "err", err)
		return
	}

	if idsErr == nil {
		s.running = ids
	}

	if snap.Hash != s.last.Hash {
		running, resumable := 0, 0

		for _, x := range snap.Sessions {
			switch x.State {
			case driver.Running:
				running++
			case driver.Resumable:
				resumable++
			}
		}

		attrs := []any{"folders", len(snap.Folders), "running", running, "resumable", resumable}
		if snap.Omitted != nil {
			attrs = append(attrs, "omitted_sessions", snap.Omitted.Sessions, "omitted_folders", snap.Omitted.Folders)
		}

		s.log.Info("inventory", attrs...)
	}

	s.last = snap
}
