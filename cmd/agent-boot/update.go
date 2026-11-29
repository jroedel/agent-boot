package main

// The program's side of updating itself (docs/08-install-update-and-releases.md,
// "Updating itself"). foundation/selfupdate finds, verifies and swaps a
// release, and keeps probation; what only the program can do is here: the key
// it was built with, the update command, and the exit code that asks systemd
// to start the new version.
//
// Carried over from reconcile-checks' cmd/reconcile-checks/update.go, minus
// the desktop relaunch. A daemon has a service manager, so it restarts the
// way sion-backup's does: by exiting with updateExitCode (sion-backup's
// cmd/sion-backup/update.go).

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/jroedel/agent-boot/foundation/logger"
	"github.com/jroedel/agent-boot/foundation/selfupdate"
)

// releaseKey is the public half of the release signing key, as the standard
// base64 of its 32 bytes, stamped by the build:
// -ldflags "-X main.releaseKey=…". A release build takes it from
// release-key.pub, which a person commits (docs/08, "The release signing
// key"); the self-update test builds with a key of its own. A build without
// one never updates (selfupdate.ErrNoKey).
//
// Stamped rather than embedded from a file so that a test can build the
// program unchanged with its own key, and so that a build from a checkout
// with no key file is a build that says so, not one that fails to compile.
var releaseKey = ""

// updateExitCode is what the daemon exits with after replacing itself, or
// after going back to the previous version. 75 is EX_TEMPFAIL: "try again",
// which is what systemd does under Restart=always. sion-backup uses the same
// code for the same reason.
const updateExitCode = 75

// updateCheckEvery is how often the daemon asks GitHub for a newer release.
// Hourly, as sion-backup: "within the hour of a merge" is the promise in
// docs/08, and an hour is far inside GitHub's unauthenticated rate limit.
const updateCheckEvery = time.Hour

// updateRetryAfter is the wait after a check that failed, doubling with each
// failure in a row up to updateCheckEvery. A failure is nearly always the
// network (a DNS lookup that timed out, a laptop just woken), and waiting a
// whole hour after one broke the promise of "within the hour" on the first
// machine. Doubling keeps a machine that is offline for a day from asking
// every five minutes all day: 5, 10, 20, 40, then hourly.
const updateRetryAfter = 5 * time.Minute

// nextUpdateCheck is how long to wait after failures failed checks in a row.
func nextUpdateCheck(failures int) time.Duration {
	if failures <= 0 {
		return updateCheckEvery
	}

	wait := updateRetryAfter
	for range failures - 1 {
		if wait *= 2; wait >= updateCheckEvery {
			return updateCheckEvery
		}
	}

	return wait
}

// errUpdated ends the daemon so that systemd starts the version now on disk.
var errUpdated = errors.New("a different version is on the disk now")

// updateKey decodes releaseKey: nil when there is none.
func updateKey() (ed25519.PublicKey, error) {
	if releaseKey == "" {
		return nil, nil
	}

	b, err := base64.StdEncoding.DecodeString(releaseKey)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("this build's update key is not an Ed25519 public key, so it can't check updates")
	}

	return b, nil
}

// keyWord is the key's fingerprint as `version` prints it: "key:" and the
// first 16 hex digits of its SHA-256, "key:none" without one. A release gate
// compares it with release-key.pub's, so that a published binary is known to
// carry the real key and not a test one. One word, because the smoke test
// reads `version` word by word.
func keyWord() string {
	k, err := updateKey()

	switch {
	case err != nil:
		return "key:invalid"
	case k == nil:
		return "key:none"
	}

	sum := sha256.Sum256(k)

	return "key:" + hex.EncodeToString(sum[:8])
}

// newUpdater is the updater for this build.
func newUpdater(log *slog.Logger) (*selfupdate.Updater, error) {
	key, err := updateKey()
	if err != nil {
		return nil, err
	}

	return selfupdate.New(selfupdate.Config{Current: version, Key: key, Log: log})
}

// updateTimeout bounds one update, download and smoke test included.
const updateTimeout = 15 * time.Minute

// updateCommand is `agent-boot update`: for a person at the machine, and for
// the self-update test. Nobody needs it in the ordinary run of things; the
// daemon checks hourly.
func updateCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent-boot update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	check := fs.Bool("check", false, "say whether there is a newer release, and install nothing")
	forget := fs.Bool("forget", false, "let this machine install again the versions it gave up on")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}

		return 2
	}

	u, err := newUpdater(logger.New(quiet{stderr}, slog.LevelInfo))
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), updateTimeout)
	defer cancel()

	if *forget {
		if err := u.Forget(); err != nil {
			fmt.Fprintln(stderr, "agent-boot:", err)
			return 1
		}

		fmt.Fprintln(stdout, "This machine will install again the versions it gave up on.")

		return 0
	}

	if *check {
		rel, ok, err := u.Latest(ctx)

		switch {
		case err != nil:
			fmt.Fprintln(stderr, "agent-boot:", err)
			return 1
		case !ok:
			fmt.Fprintf(stdout, "%s is the version to have: there is nothing newer to install.\n", version)
		default:
			fmt.Fprintf(stdout, "%s is available, and verified; this is %s.\n", rel.Version, version)
		}

		return 0
	}

	rel, ok, err := u.Apply(ctx)

	switch {
	case err != nil:
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	case !ok:
		fmt.Fprintf(stdout, "%s is the version to have: there is nothing newer to install.\n", version)
	default:
		fmt.Fprintf(stdout, "Installed %s. The service starts it at its next restart: systemctl --user restart agent-boot\n", rel.Version)
	}

	return 0
}

// superviseLastUpdate decides what to do about the last update, using
// nothing but this binary's path and the probation file beside it. The daemon
// calls it before reading its config, so that a release whose config loading
// or wiring is broken still gets rolled back (sion-backup's
// superviseLastUpdate, and docs/08, "Probation and rollback").
//
// It reports the updater (nil when this build can't update) and whether the
// previous version was put back, in which case the caller exits with
// updateExitCode so that systemd starts it.
func superviseLastUpdate(ctx context.Context, log *slog.Logger) (*selfupdate.Updater, bool) {
	u, err := newUpdater(log)
	if err != nil {
		log.Warn("this build can't update itself", "err", err)
		return nil, false
	}

	start := u.Start(ctx)

	switch start.Outcome {
	case selfupdate.RolledBack:
		log.Warn("went back to the previous version; exiting so systemd starts it",
			"gave_up_on", start.Failed, "now", start.Version)

		return u, true
	case selfupdate.Stuck:
		log.Error("a version failed probation and the previous one could not be restored; carrying on",
			"version", start.Version)
	}

	return u, false
}

// checkForUpdate asks for a newer release and installs it. It reports true
// when one was installed, which ends the daemon with updateExitCode, and an
// error when the check itself failed and should be tried again soon.
func checkForUpdate(ctx context.Context, log *slog.Logger, u *selfupdate.Updater) (bool, error) {
	if u == nil {
		return false, nil
	}

	ctx, cancel := context.WithTimeout(ctx, updateTimeout)
	defer cancel()

	rel, ok, err := u.Apply(ctx)

	switch {
	case errors.Is(err, selfupdate.ErrNoKey):
		// Said once at start; not worth a line an hour. A development build
		// gets no error at all: Latest declines to ask for it.
		return false, nil
	case errors.Is(err, selfupdate.ErrNoRelease):
		log.Info("no release to install yet", "err", err)
		return false, nil
	case err != nil:
		return false, err
	case !ok:
		return false, nil
	}

	log.Info("installed a newer release; exiting so systemd starts it", "now", rel.Version)

	return true, nil
}
