package main

// The inventory: `agent-boot inventory` prints what would be reported, and
// the daemon scans at start and every few minutes (docs/03-inventory.md).
// Nothing is sent anywhere yet; the eumaeus client arrives in a later
// milestone.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"time"

	"github.com/jroedel/agent-boot/business/domain/driver"
	"github.com/jroedel/agent-boot/business/domain/driver/claudecode"
	"github.com/jroedel/agent-boot/business/domain/inventory/inventorybus"
)

// scanEvery is how often the daemon scans (docs/03, "Searching").
const scanEvery = 5 * time.Minute

// scanConfig turns the config into what a scan needs.
func scanConfig(cfg config) inventorybus.Config {
	home, _ := os.UserHomeDir()

	name := cfg.MachineName
	if name == "" {
		name, _ = os.Hostname()
	}

	var drivers []driver.Driver

	if cfg.claudeEnabled() {
		age, _ := parseAge(cfg.Drivers.ClaudeCode.ResumableMaxAge) // checked when the config was loaded

		drivers = append(drivers, claudecode.New(claudecode.Config{
			Home:            home,
			ResumableMaxAge: age,
			SendTitles:      cfg.sendTitles(),
			PermissionModes: cfg.Drivers.ClaudeCode.AllowedPermissionModes,
		}))
	}

	return inventorybus.Config{
		Machine:  inventorybus.Machine{Name: name, OS: runtime.GOOS, Arch: runtime.GOARCH, AgentBootVersion: version},
		Roots:    cfg.Roots,
		MaxDepth: cfg.MaxDepth,
		Exclude:  cfg.Exclude,
		Include:  cfg.Include,
		Home:     home,
		Drivers:  drivers,
	}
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

	snap, err := inventorybus.Scan(context.Background(), scanConfig(cfg), time.Now())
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

// scanner runs the daemon's scans and remembers the last one.
type scanner struct {
	cfg  inventorybus.Config
	log  *slog.Logger
	last inventorybus.Snapshot
}

// scan scans once and logs a line when the snapshot changed.
func (s *scanner) scan(ctx context.Context) {
	snap, err := inventorybus.Scan(ctx, s.cfg, time.Now())
	if err != nil {
		s.log.Warn("scanning the inventory failed", "err", err)
		return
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
