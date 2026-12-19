package main

import (
	"context"
	"log/slog"
	"sync"
	"testing"

	"github.com/jroedel/agent-boot/business/domain/driver"
	"github.com/jroedel/agent-boot/business/domain/inventory/inventorybus"
)

// liveDriver is a driver whose running sessions a test changes.
type liveDriver struct {
	mu      sync.Mutex
	running []string
}

func (d *liveDriver) set(ids ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.running = ids
}

func (d *liveDriver) Name() string                              { return "fake" }
func (d *liveDriver) Check(context.Context) driver.Capabilities { return driver.Capabilities{} }

func (d *liveDriver) Sessions(context.Context) ([]driver.Session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	out := make([]driver.Session, 0, len(d.running))
	for _, id := range d.running {
		out = append(out, driver.Session{Driver: "fake", ID: id, Folder: "/work/app", State: driver.Running})
	}

	return out, nil
}

func (d *liveDriver) Running(context.Context) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	return append([]string(nil), d.running...), nil
}

func (d *liveDriver) FolderTrust(string) driver.Trust  { return driver.NotApplicable }
func (d *liveDriver) FolderFlags(string) []driver.Flag { return nil }
func (d *liveDriver) LaunchCommand(driver.LaunchSpec) (driver.Command, error) {
	return driver.Command{}, nil
}
func (d *liveDriver) ResumeCommand(driver.ResumeSpec) (driver.Command, error) {
	return driver.Command{}, nil
}
func (d *liveDriver) Ready(int) (driver.Started, error)   { return driver.Started{}, nil }
func (d *liveDriver) Companions() []string                { return nil }
func (d *liveDriver) TrustPrompt(string) (bool, []string) { return false, nil }

// A session that starts or ends is a change until the next scan takes it
// in, and then it isn't, so the poll sends once and not at every turn.
func TestASessionStartingOrEndingIsAChangeUntilTheNextScan(t *testing.T) {
	d := &liveDriver{}
	d.set("s-a")

	s := &scanner{cfg: inventorybus.Config{Home: t.TempDir(), Drivers: []driver.Driver{d}}, log: slog.New(slog.DiscardHandler)}
	ctx := t.Context()

	if !s.sessionsChanged(ctx) {
		t.Error("before any scan, a running session should read as a change")
	}

	s.scan(ctx)

	if s.sessionsChanged(ctx) {
		t.Error("right after a scan, nothing should have changed")
	}

	d.set()

	if !s.sessionsChanged(ctx) {
		t.Error("a session that ended wasn't noticed")
	}

	s.scan(ctx)

	if s.sessionsChanged(ctx) {
		t.Error("the scan didn't take in the ended session")
	}

	d.set("s-b")

	if !s.sessionsChanged(ctx) {
		t.Error("a session that started wasn't noticed")
	}
}
