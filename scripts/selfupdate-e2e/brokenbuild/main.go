// Command brokenbuild is a release that passes every check self-update makes
// and then doesn't work. Ported from sion-backup's.
//
// It answers `version` with the version it was stamped with, which is the
// whole smoke test, and then fails in one of two ways, stamped as mode:
//
//   - hang: it starts and never answers. Kept from reconcile-checks, where a
//     watching process rolls it back; under systemd nothing does (docs/08,
//     Open questions), so the self-update test doesn't offer it today.
//   - crash: it runs the probation check exactly as cmd/agent-boot does,
//     then dies where reading the config would. Restarted by systemd three
//     times, the fourth start gives up on it, puts the previous version back,
//     and exits 75 so that systemd starts that one.
//
// A build that dies before the probation check can't roll itself back; that
// is the design's real limit, and the smoke test, which runs the downloaded
// binary before it is installed, is what covers it.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"time"

	"github.com/jroedel/agent-boot/foundation/selfupdate"
)

// Stamped as the real binary's are.
var (
	version = "dev"
	mode    = "crash"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Printf("agent-boot %s %s/%s %s key:broken\n", version, runtime.GOOS, runtime.GOARCH, runtime.Version())
		return
	}

	if mode == "hang" {
		fmt.Fprintln(os.Stderr, "agent-boot: opening the register: waiting for a lock that never comes")
		time.Sleep(time.Hour)

		return
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	u, err := selfupdate.New(selfupdate.Config{Current: version, Log: log})
	if err != nil {
		log.Warn("cannot watch the last update", "err", err)
	}

	if u != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		start := u.Start(ctx)
		cancel()

		if start.Outcome == selfupdate.RolledBack {
			// As cmd/agent-boot does: exit 75, so that systemd starts the
			// version now on the disk.
			log.Warn("went back to the previous version; exiting so systemd starts it", "gave_up_on", start.Failed, "now", start.Version)
			os.Exit(75)
		}
	}

	fmt.Fprintln(os.Stderr, "agent-boot: reading the config: no such setting as roots")
	os.Exit(1)
}
