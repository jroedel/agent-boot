package main

// `agent-boot status` (docs/09-ci-and-operations.md, "agent-boot status"):
// one answer to "is this machine all right?", built from local state only.
//
// The daemon and the command are separate processes, so the daemon writes
// what only it knows (when it last reached eumaeus, when it last checked for
// an update) to status.json in the state directory, and the command reads it
// beside facts it can find for itself. A file, not a route on the loopback
// listener: loopback answers every user on the machine, and the state
// directory only this one.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jroedel/agent-boot/app/domain/requestapp"
	"github.com/jroedel/agent-boot/foundation/paths"
)

// statusFileName is the daemon's status in the state directory.
const statusFileName = "status.json"

// statusEvery is how often the daemon rewrites its status when nothing has
// changed but the time of the last poll.
const statusEvery = time.Minute

// failingTooLong is how long eumaeus may fail before status says a person
// is needed.
const failingTooLong = 10 * time.Minute

// daemonStatus is status.json.
type daemonStatus struct {
	Version   string            `json:"version"`
	PID       int               `json:"pid"`
	StartedAt time.Time         `json:"started_at"`
	WrittenAt time.Time         `json:"written_at"`
	Eumaeus   string            `json:"eumaeus"` // off, not_enrolled, retired, on
	Talk      *requestapp.Stats `json:"talk,omitempty"`
	Inventory inventoryStatus   `json:"inventory"`
	Updates   updateStatus      `json:"updates"`
}

type inventoryStatus struct {
	Folders   int       `json:"folders"`
	Running   int       `json:"running"`
	Resumable int       `json:"resumable"`
	Omitted   int       `json:"omitted,omitempty"`
	ScannedAt time.Time `json:"scanned_at,omitzero"`
}

type updateStatus struct {
	CheckedAt time.Time `json:"checked_at,omitzero"`
	Error     string    `json:"error,omitempty"`
	NextAt    time.Time `json:"next_at,omitzero"`
}

// statusFile writes the daemon's status. It gathers from its sources at each
// write, so a write is never a stale mix.
type statusFile struct {
	dir  string
	talk *talker
	inv  *scanner
	log  *slog.Logger

	mu sync.Mutex
	st daemonStatus
}

func newStatusFile(dir string, talk *talker, inv *scanner, log *slog.Logger) *statusFile {
	return &statusFile{
		dir:  dir,
		talk: talk,
		inv:  inv,
		log:  log,
		st:   daemonStatus{Version: version, PID: os.Getpid(), StartedAt: time.Now()},
	}
}

// updated records an update check.
func (f *statusFile) updated(err error, next time.Duration) {
	f.mu.Lock()
	f.st.Updates = updateStatus{CheckedAt: time.Now(), NextAt: time.Now().Add(next)}
	if err != nil {
		f.st.Updates.Error = err.Error()
	}
	f.mu.Unlock()

	f.write()
}

// write writes the status now. A failure is logged and otherwise ignored:
// status is for a person, and the daemon's work doesn't depend on it.
func (f *statusFile) write() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.st.Eumaeus, f.st.Talk = f.talk.state()
	f.st.Inventory = f.inv.counts()
	f.st.WrittenAt = time.Now()

	b, err := json.MarshalIndent(f.st, "", "  ")
	if err == nil {
		err = writePrivate(f.dir, statusFileName, append(b, '\n'))
	}

	if err != nil {
		f.log.Warn("writing status.json failed; agent-boot status will be out of date", "err", err)
	}
}

func readStatus(dirs paths.Dirs) (daemonStatus, bool) {
	var st daemonStatus

	b, err := os.ReadFile(filepath.Join(dirs.Data, statusFileName))
	if err != nil || json.Unmarshal(b, &st) != nil {
		return daemonStatus{}, false
	}

	return st, true
}

// statusCommand is `agent-boot status`. It exits 1 when something needs a
// person: the service isn't running, eumaeus refused the token, or eumaeus
// has failed for more than ten minutes.
func statusCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent-boot status", flag.ContinueOnError)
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

	cfg, err := loadConfig(filepath.Join(dirs.Config, "config.toml"))
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	r := statusReport{now: time.Now(), cfg: cfg, dirs: dirs, configFlag: *configPath}

	return r.print(ctx, stdout)
}

// statusReport is one status, being printed.
type statusReport struct {
	now        time.Time
	cfg        config
	dirs       paths.Dirs
	configFlag string
	trouble    bool
}

func (r *statusReport) line(w io.Writer, label, format string, args ...any) {
	fmt.Fprintf(w, "%-9s %s\n", label, fmt.Sprintf(format, args...))
}

func (r *statusReport) print(ctx context.Context, w io.Writer) int {
	fmt.Fprintf(w, "agent-boot %s %s/%s (%s)\n", version, runtime.GOOS, runtime.GOARCH, keyWord())

	st, haveStatus := readStatus(r.dirs)
	r.service(ctx, w, st, haveStatus)

	wiring := wire(r.cfg, r.dirs, r.configFlag, nil)
	r.machine(w, wiring.machine)
	r.eumaeus(w, st, haveStatus)
	r.inventory(w, st, haveStatus)
	r.drivers(ctx, w, wiring)
	r.updates(w, st, haveStatus)
	r.sessions(ctx, w, wiring)

	if r.trouble {
		return 1
	}

	return 0
}

// service says whether the daemon answers its /healthz.
func (r *statusReport) service(ctx context.Context, w io.Writer, st daemonStatus, haveStatus bool) {
	how := "systemctl --user status agent-boot"
	if r.configFlag != "" {
		how = "agent-boot daemon --config " + r.configFlag
	}

	running, answer := healthz(ctx, r.dirs)
	if !running {
		r.trouble = true
		r.line(w, "service", "not running (%s)", how)

		return
	}

	msg := "running, " + answer
	if haveStatus && r.now.Sub(st.WrittenAt) > 3*statusEvery {
		msg += fmt.Sprintf("; its status was last written %s ago", ago(r.now.Sub(st.WrittenAt)))
	} else if haveStatus {
		msg += fmt.Sprintf(", up %s", ago(r.now.Sub(st.StartedAt)))
	}

	r.line(w, "service", "%s", msg)
}

// healthz asks the daemon's own /healthz, at the address it wrote down.
func healthz(ctx context.Context, dirs paths.Dirs) (bool, string) {
	b, err := os.ReadFile(filepath.Join(dirs.Data, "healthz.addr"))
	if err != nil {
		return false, ""
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+strings.TrimSpace(string(b))+"/healthz", nil)
	if err != nil {
		return false, ""
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, ""
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))

	return resp.StatusCode == http.StatusOK, strings.TrimSpace(string(body))
}

func (r *statusReport) machine(w io.Writer, name string) {
	token := readToken(r.dirs)
	if token == "" {
		r.line(w, "machine", "%s, not enrolled", name)
		return
	}

	// The last four characters only, enough to tell two tokens apart.
	r.line(w, "machine", "%s, enrolled (token …%s)", name, token[max(0, len(token)-4):])
}

func (r *statusReport) eumaeus(w io.Writer, st daemonStatus, haveStatus bool) {
	switch {
	case !r.cfg.Eumaeus.Enabled:
		r.line(w, "eumaeus", "off ([eumaeus] enabled = false)")
		return
	case readToken(r.dirs) == "":
		r.line(w, "eumaeus", "on, but this machine isn't enrolled: issue a code on the Workbench page, then agent-boot enroll <code>")
		return
	case !haveStatus:
		r.line(w, "eumaeus", "on; the service hasn't reported yet")
		return
	case st.Eumaeus == eumaeusRetired:
		r.trouble = true
		r.line(w, "eumaeus", "eumaeus refused this machine's token: enroll it again with a new code (agent-boot enroll <code>)")

		return
	case st.Talk == nil:
		r.line(w, "eumaeus", "on; the service hasn't started talking yet (restart it after turning eumaeus on)")
		return
	}

	t := st.Talk

	if !t.FailingSince.IsZero() {
		failing := r.now.Sub(t.FailingSince)
		if failing > failingTooLong {
			r.trouble = true
		}

		r.line(w, "eumaeus", "failing for %s: %s", ago(failing), t.LastError)

		return
	}

	parts := []string{fmt.Sprintf("last request poll %s (every %s)", since(r.now, t.LastPoll), requestapp.RequestEvery)}
	parts = append(parts, "heartbeat "+since(r.now, t.LastHeartbeat))

	if !t.LastRequest.IsZero() {
		parts = append(parts, "last request "+since(r.now, t.LastRequest))
	}

	r.line(w, "eumaeus", "%s", strings.Join(parts, ", "))
}

func (r *statusReport) inventory(w io.Writer, st daemonStatus, haveStatus bool) {
	if !haveStatus || st.Inventory.ScannedAt.IsZero() {
		r.line(w, "inventory", "not scanned yet (agent-boot inventory shows what it would report)")
		return
	}

	i := st.Inventory
	msg := fmt.Sprintf("%s, %d running, %d resumable; scanned %s", plural(i.Folders, "folder"), i.Running, i.Resumable, since(r.now, i.ScannedAt))

	if i.Omitted > 0 {
		msg += fmt.Sprintf("; %d left out to fit eumaeus's limits", i.Omitted)
	}

	if st.Talk != nil && !st.Talk.LastInventory.IsZero() {
		msg += ", sent " + since(r.now, st.Talk.LastInventory)
	}

	r.line(w, "inventory", "%s", msg)
}

func (r *statusReport) drivers(ctx context.Context, w io.Writer, wiring wiring) {
	if len(wiring.scan.Drivers) == 0 {
		r.line(w, "drivers", "none enabled")
		return
	}

	for _, d := range wiring.scan.Drivers {
		caps := d.Check(ctx)

		msg := d.Name()
		if caps.Version != "" {
			msg += " " + caps.Version
		}

		switch {
		case caps.Problem != "":
			msg += ": " + caps.Problem
		case caps.LoggedIn:
			msg += ", logged in"
		}

		r.line(w, "drivers", "%s", msg)
	}
}

func (r *statusReport) updates(w io.Writer, st daemonStatus, haveStatus bool) {
	msg := "not checked yet"

	switch u := st.Updates; {
	case !haveStatus || u.CheckedAt.IsZero():
	case u.Error != "":
		msg = fmt.Sprintf("the last check failed %s: %s", since(r.now, u.CheckedAt), u.Error)
	default:
		msg = "checked " + since(r.now, u.CheckedAt)
	}

	if haveStatus && !st.Updates.NextAt.IsZero() && st.Updates.NextAt.After(r.now) {
		msg += fmt.Sprintf(", next in %s", ago(st.Updates.NextAt.Sub(r.now)))
	}

	if u, err := newUpdater(slog.New(slog.DiscardHandler)); err == nil {
		if refused := u.Refused(); len(refused) > 0 {
			msg += fmt.Sprintf("; refused here: %s (agent-boot update --forget tries them again)", strings.Join(refused, ", "))
		}
	}

	r.line(w, "updates", "%s", msg)
}

func (r *statusReport) sessions(ctx context.Context, w io.Writer, wiring wiring) {
	started, err := wiring.runner.Started(ctx)

	switch {
	case err != nil:
		r.line(w, "sessions", "the started-sessions file couldn't be read: %v", err)
	case len(started) == 0:
		r.line(w, "sessions", "none started by agent-boot")
	default:
		for i, s := range started {
			label := ""
			if i == 0 {
				label = "sessions"
			}

			r.line(w, label, "%s %s (running %s)", s.ID, s.Name, ago(r.now.Sub(s.StartedAt)))
		}
	}
}

// plural is "1 folder" or "61 folders".
func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}

	return fmt.Sprintf("%d %ss", n, word)
}

// since is "41s ago", or "never".
func since(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}

	return ago(now.Sub(t)) + " ago"
}

// ago is a duration as a person says it: 41s, 3m, 1h12m, 2d.
func ago(d time.Duration) string {
	d = max(d, 0)

	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}
