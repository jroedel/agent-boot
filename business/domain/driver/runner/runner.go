// Package runner starts, resumes and stops sessions the same way for every
// driver (docs/04-drivers.md, "The terminal layer"): each session is a tmux
// window, in one tmux server with a unit of its own, holding a systemd scope
// with the agent in it. A driver says what to run; this package checks the
// request (docs/07-security.md), runs it, waits for the agent to come up,
// and keeps the record of what it started.
//
// Nothing here runs a shell. The driver's argument list goes to tmux, which
// runs it directly.
package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jroedel/agent-boot/business/domain/companion"
	"github.com/jroedel/agent-boot/business/domain/driver"
	"github.com/jroedel/agent-boot/foundation/systemd"
	"github.com/jroedel/agent-boot/foundation/tmux"
)

// Policy is what this machine allows one driver to do (docs/07, "What a
// request can do, decided by the machine").
type Policy struct {
	Driver driver.Driver

	// Title is the agent's name as a person says it, "Claude Code".
	Title string

	// AllowedModes are the permission modes a request may ask for, and
	// DefaultMode the one used when it asks for none. A driver with no idea
	// of modes leaves both empty.
	AllowedModes []string
	DefaultMode  string

	// AllowTrustFromPhone lets a request from the phone say "I trust this
	// folder" (docs/04, "Folder trust").
	AllowTrustFromPhone bool

	// AllowOpeningPrompt lets a request from the phone carry an opening
	// prompt (docs/07, "An opening prompt"). One typed at the desk is always
	// allowed.
	AllowOpeningPrompt bool
}

// Folder is a folder in the current inventory, with its safety flags.
type Folder struct {
	Path  string
	Flags []driver.Flag
}

// Config is what the runner needs.
type Config struct {
	// Machine is this machine's name, for the sentences a person reads.
	Machine string

	// Prefix names the tmux socket and the units: <prefix>-tmux.service,
	// <prefix>-session-<id>.scope. "agent-boot" on a real install; a
	// development config sets its own (docs/02, "Configuration").
	Prefix string

	// StateDir holds started.json; RuntimeDir holds the tmux socket.
	StateDir   string
	RuntimeDir string

	// Roots are the configured roots, absolute.
	Roots []string

	// Folders lists the current inventory's folders. A launch is only for
	// one of them.
	Folders func(ctx context.Context) ([]Folder, error)

	// Drivers are the enabled drivers, by name.
	Drivers map[string]Policy

	// Companions are the companions this machine enabled, by name.
	Companions map[string]companion.Companion

	// OnStarted, when set, is called after a session came up, whether a
	// person or the phone asked for it: it opens the window at the desk
	// (docs/04, "Seeing it at the desk"). It must not fail the launch, so it
	// returns nothing.
	OnStarted func(ctx context.Context, res Result)

	// ReadyTimeout bounds the wait for an agent to come up; 45 s by
	// default, which covers answering a trust prompt on a slow start.
	ReadyTimeout time.Duration

	Log *slog.Logger
}

// Runner starts, resumes and stops sessions.
type Runner struct {
	cfg     Config
	term    terminal
	sys     system
	records records
	poll    time.Duration
}

// terminal is the part of tmux the runner uses; a test supplies its own.
type terminal interface {
	Up(ctx context.Context) bool
	HasSession(ctx context.Context) bool
	NewWindow(ctx context.Context, name, dir string, argv []string) (tmux.Window, error)
	Screen(ctx context.Context, window string) (string, error)
	Tail(ctx context.Context, window string, lines int) (string, error)
	Send(ctx context.Context, window string, keys ...string) error
	WindowState(ctx context.Context, window string) tmux.State
	Kill(ctx context.Context, window string) error
}

// system is the part of systemd the runner uses; a test supplies its own.
type system interface {
	StartTerminal(ctx context.Context) error
	ScopeArgs(unit string, argv []string) ([]string, error)
	Active(ctx context.Context, unit string) bool
	Stop(ctx context.Context, unit string) error
}

// New makes a runner.
func New(cfg Config) *Runner {
	if cfg.Prefix == "" {
		cfg.Prefix = "agent-boot"
	}

	if cfg.ReadyTimeout == 0 {
		cfg.ReadyTimeout = 45 * time.Second
	}

	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}

	srv := tmux.Server{Socket: Socket(cfg.RuntimeDir, cfg.Prefix)}

	return &Runner{
		cfg:     cfg,
		term:    srv,
		sys:     realSystem{server: srv, unit: cfg.Prefix + "-tmux.service"},
		records: records{path: filepath.Join(cfg.StateDir, "started.json")},
		poll:    300 * time.Millisecond,
	}
}

// Socket is the tmux server's socket for prefix.
func Socket(runtimeDir, prefix string) string {
	return filepath.Join(runtimeDir, prefix+"-tmux.sock")
}

// Launch is a request to start a new session.
type Launch struct {
	Driver         string
	Folder         string
	Name           string
	PermissionMode string
	Companions     []string
	Prompt         string // the session's first message; never logged or recorded
	TrustFolder    bool
	FromPhone      bool
}

// Resume is a request to continue a session.
type Resume struct {
	Driver         string
	SessionID      string
	Name           string
	PermissionMode string
	Companions     []string
	Prompt         string // the session's next message; never logged or recorded
	TrustFolder    bool
	FromPhone      bool
}

// Result is a session that came up.
type Result struct {
	driver.Started
	ID     string `json:"id"` // the short ID naming the scope, which attach and stop also take
	Folder string `json:"folder"`
	Window string `json:"window"`
}

// Launch starts a session in a folder from the inventory.
func (r *Runner) Launch(ctx context.Context, req Launch) (Result, error) {
	p, err := r.policy(req.Driver)
	if err != nil {
		return Result{}, err
	}

	folder, flags, err := r.checkFolder(ctx, req.Folder)
	if err != nil {
		return Result{}, err
	}

	name, mode, err := r.checkNameAndMode(p, req.Name, req.PermissionMode, folder)
	if err != nil {
		return Result{}, err
	}

	prompt, err := r.checkPrompt(p, req.Prompt, req.FromPhone)
	if err != nil {
		return Result{}, err
	}

	if err := r.checkTrust(p, folder, flags, req.TrustFolder, req.FromPhone); err != nil {
		return Result{}, err
	}

	if err := r.ensureCompanions(ctx, p, req.Companions); err != nil {
		return Result{}, err
	}

	cmd, err := p.Driver.LaunchCommand(driver.LaunchSpec{Folder: folder, Name: name, PermissionMode: mode, Companions: req.Companions, Prompt: prompt})
	if err != nil {
		return Result{}, err
	}

	return r.run(ctx, p, cmd, name, req.TrustFolder)
}

// Resume continues a resumable session, in the folder it recorded.
func (r *Runner) Resume(ctx context.Context, req Resume) (Result, error) {
	p, err := r.policy(req.Driver)
	if err != nil {
		return Result{}, err
	}

	sessions, err := p.Driver.Sessions(ctx)
	if err != nil {
		return Result{}, err
	}

	i := slices.IndexFunc(sessions, func(s driver.Session) bool { return s.ID == req.SessionID })
	if i < 0 {
		return Result{}, driver.Refusef("%s on %s has no session %s to resume.", p.Title, r.cfg.Machine, req.SessionID)
	}

	s := sessions[i]
	if s.State == driver.Running {
		// Two processes on one transcript would interleave their writes.
		return Result{}, driver.Refusef("Session %s is already running on %s, so it can't be resumed as well.", s.ID, r.cfg.Machine)
	}

	folder, err := filepath.EvalSymlinks(s.Folder)
	if err != nil {
		return Result{}, driver.Refusef("%s no longer exists on %s.", s.Folder, r.cfg.Machine)
	}

	name, mode, err := r.checkNameAndMode(p, req.Name, req.PermissionMode, folder)
	if err != nil {
		return Result{}, err
	}

	prompt, err := r.checkPrompt(p, req.Prompt, req.FromPhone)
	if err != nil {
		return Result{}, err
	}

	// Trust can be withdrawn after a session starts, or the folder replaced
	// by a fresh clone, so it is checked again (docs/04, "Folder trust").
	if err := r.checkTrust(p, folder, nil, req.TrustFolder, req.FromPhone); err != nil {
		return Result{}, err
	}

	if err := r.ensureCompanions(ctx, p, req.Companions); err != nil {
		return Result{}, err
	}

	cmd, err := p.Driver.ResumeCommand(driver.ResumeSpec{SessionID: s.ID, Folder: folder, Name: name, PermissionMode: mode, Companions: req.Companions, Prompt: prompt})
	if err != nil {
		return Result{}, err
	}

	return r.run(ctx, p, cmd, name, req.TrustFolder)
}

// Stop stops a session this agent-boot started, found by its agent session
// ID, its short ID or its name. Stopping the scope ends the agent and
// everything it started, and nothing else.
func (r *Runner) Stop(ctx context.Context, key string) (Record, error) {
	rec, err := r.find(key)
	if err != nil {
		return Record{}, err
	}

	if r.sys.Active(ctx, rec.Unit) {
		if err := r.sys.Stop(ctx, rec.Unit); err != nil {
			return rec, fmt.Errorf("stopping %s on %s failed: %w", rec.Name, r.cfg.Machine, err)
		}
	}

	// A stopped agent's window stays open, dead, to show why it ended; this
	// one ended because it was asked to.
	_ = r.term.Kill(ctx, rec.Window)

	return rec, r.records.remove(rec.ID)
}

// Started lists the sessions this agent-boot started that are still running.
func (r *Runner) Started(ctx context.Context) ([]Record, error) {
	list, err := r.records.load()

	return slices.DeleteFunc(list, func(x Record) bool { return !r.sys.Active(ctx, x.Unit) }), err
}

// StartedSession reports whether this agent-boot started the session with
// this agent session ID. It reads the file each time; the file is small.
func (r *Runner) StartedSession(sessionID string) bool {
	list, _ := r.records.load()

	return slices.ContainsFunc(list, func(x Record) bool { return x.SessionID == sessionID })
}

// AttachTarget is the window to show for key (a name or an ID), or "" for
// none in particular; it fails when there is no session to show.
func (r *Runner) AttachTarget(ctx context.Context, key string) (string, error) {
	// The server outlives its last session, so ask for the session.
	if !r.term.HasSession(ctx) {
		return "", driver.Refusef("No sessions are running on %s.", r.cfg.Machine)
	}

	if key == "" {
		return "", nil
	}

	rec, err := r.find(key)
	if err != nil {
		return "", err
	}

	return rec.Window, nil
}

func (r *Runner) find(key string) (Record, error) {
	list, err := r.records.load()
	if err != nil {
		return Record{}, err
	}

	var found []Record

	for _, x := range list {
		if key != "" && (x.SessionID == key || x.ID == key || x.Name == key) {
			found = append(found, x)
		}
	}

	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		// Only sessions this agent-boot started may be stopped (docs/07);
		// one started at the desk is the desk's.
		return Record{}, driver.Refusef("agent-boot on %s didn't start a session %q, so it won't touch it.", r.cfg.Machine, key)
	default:
		return Record{}, driver.Refusef("More than one session on %s is called %q; use its session ID.", r.cfg.Machine, key)
	}
}

func (r *Runner) policy(name string) (Policy, error) {
	p, ok := r.cfg.Drivers[name]
	if !ok {
		return Policy{}, driver.Refusef("The %s driver isn't enabled on %s.", name, r.cfg.Machine)
	}

	return p, nil
}

// checkFolder resolves a launch's folder and makes sure it is one of the
// inventory's, under a root, after symlinks (docs/07).
func (r *Runner) checkFolder(ctx context.Context, folder string) (string, []driver.Flag, error) {
	if !filepath.IsAbs(folder) {
		return "", nil, driver.Refusef("%q isn't a full path to a folder.", folder)
	}

	real, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return "", nil, driver.Refusef("%s doesn't exist on %s.", folder, r.cfg.Machine)
	}

	if info, err := os.Stat(real); err != nil || !info.IsDir() {
		return "", nil, driver.Refusef("%s isn't a folder on %s.", folder, r.cfg.Machine)
	}

	notListed := driver.Refusef("%s isn't one of the folders agent-boot lists on %s.", folder, r.cfg.Machine)

	if !slices.ContainsFunc(r.cfg.Roots, func(root string) bool {
		rr, err := filepath.EvalSymlinks(root)
		return err == nil && within(real, rr)
	}) {
		return "", nil, notListed
	}

	if r.cfg.Folders == nil {
		return "", nil, notListed
	}

	folders, err := r.cfg.Folders(ctx)
	if err != nil {
		return "", nil, err
	}

	for _, f := range folders {
		if fr, err := filepath.EvalSymlinks(f.Path); err == nil && fr == real {
			return real, f.Flags, nil
		}
	}

	return "", nil, notListed
}

func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// checkNameAndMode settles the session's name and permission mode. A mode
// outside the allowed ones is refused, never narrowed to one that is
// allowed, so the person learns what the machine allows (docs/04).
func (r *Runner) checkNameAndMode(p Policy, name, mode, folder string) (string, string, error) {
	if name == "" {
		name = defaultName(filepath.Base(folder))
	}

	if !ValidName(name) {
		return "", "", driver.Refusef("A session name may be up to 64 letters, digits, spaces, dashes, underscores and dots; %q isn't one.", name)
	}

	if mode == "" {
		mode = p.DefaultMode
	}

	if len(p.AllowedModes) > 0 && !slices.Contains(p.AllowedModes, mode) {
		return "", "", driver.Refusef("%s doesn't allow the permission mode %q; it allows %s.", r.cfg.Machine, mode, strings.Join(p.AllowedModes, ", "))
	}

	return name, mode, nil
}

// ValidName is a session name a request may give (docs/07): up to 64
// letters, digits, spaces, dashes, underscores and dots, and not only
// spaces.
func ValidName(name string) bool {
	if name == "" || len(name) > 64 || strings.TrimSpace(name) == "" {
		return false
	}

	for _, c := range name {
		if !nameRune(c) {
			return false
		}
	}

	return true
}

func nameRune(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune(" -_.", c)
}

// defaultName is a folder's name made into a valid session name.
func defaultName(base string) string {
	b := []rune(base)
	for i, c := range b {
		if !nameRune(c) {
			b[i] = '-'
		}
	}

	name := strings.Trim(string(b), " ")
	if len(name) > 64 {
		name = name[:64]
	}

	if !ValidName(name) {
		return "session"
	}

	return name
}

// MaxPromptBytes caps an opening prompt: room for a paragraph of
// instructions or a pasted error, and far inside what tmux carries in one
// command (its messages are 16 KiB).
const MaxPromptBytes = 8 << 10

// checkPrompt settles an opening prompt (docs/07, "An opening prompt"): one
// from the phone needs the machine's leave, and any prompt must be text, at
// most MaxPromptBytes, with no control characters but newlines and tabs.
//
// Trailing space is dropped, and a prompt ending in ";" gets one space back:
// tmux reads an argument ending in ";" as the end of its command, even
// after "--", and the space changes nothing for the agent.
func (r *Runner) checkPrompt(p Policy, prompt string, fromPhone bool) (string, error) {
	prompt = strings.TrimRightFunc(prompt, unicode.IsSpace)
	if prompt == "" {
		return "", nil
	}

	if fromPhone && !p.AllowOpeningPrompt {
		return "", driver.Refusef("%s doesn't take an opening prompt from the phone: start without one, and type it in the Claude app.", r.cfg.Machine)
	}

	if len(prompt) > MaxPromptBytes {
		return "", driver.Refusef("The opening prompt is %d KiB; at most %d KiB is taken.", (len(prompt)+1023)/1024, MaxPromptBytes>>10)
	}

	if !utf8.ValidString(prompt) || strings.ContainsFunc(prompt, func(c rune) bool {
		return unicode.IsControl(c) && c != '\n' && c != '\t'
	}) {
		return "", driver.Refusef("The opening prompt may hold text, newlines and tabs, and nothing else.")
	}

	if strings.HasSuffix(prompt, ";") {
		prompt += " "
	}

	return prompt, nil
}

// ensureCompanions makes sure every companion the request asked for is one
// the driver can use, the machine enabled, and is running now, before the
// agent starts (docs/04, "Companions"). One that can't be had fails the
// launch: the person asked for it, so starting without it would be a
// surprise.
func (r *Runner) ensureCompanions(ctx context.Context, p Policy, names []string) error {
	for _, name := range names {
		if !slices.Contains(p.Driver.Companions(), name) {
			return driver.Refusef("%s can't use a %s.", p.Title, name)
		}

		c, ok := r.cfg.Companions[name]
		if !ok {
			return driver.Refusef("The %s isn't enabled on %s.", name, r.cfg.Machine)
		}

		if err := c.Ensure(ctx); err != nil {
			if u, ok := errors.AsType[companion.Unavailable](err); ok {
				return driver.Refusef("%s", u.Problem)
			}

			return err
		}
	}

	return nil
}

// checkTrust refuses an untrusted folder unless the request says the person
// trusts it, and the machine lets the phone say so (docs/04, "Folder
// trust"). The refusal carries the folder's flags, so the phone can show
// what it would be trusting.
func (r *Runner) checkTrust(p Policy, folder string, flags []driver.Flag, trust, fromPhone bool) error {
	if p.Driver.FolderTrust(folder) != driver.NotTrusted {
		return nil
	}

	if !trust {
		return r.notTrusted(p, folder, flags)
	}

	if fromPhone && !p.AllowTrustFromPhone {
		return driver.Refusef("%s doesn't accept trusting a folder from the phone: open %s in %s at the desk once first.", r.cfg.Machine, p.Title, folder)
	}

	return nil
}

func (r *Runner) notTrusted(p Policy, folder string, flags []driver.Flag) driver.Refused {
	if flags == nil {
		flags = p.Driver.FolderFlags(folder)
	}

	return driver.Refused{
		Code:    "folder_not_trusted",
		Message: fmt.Sprintf("%s isn't trusted by %s on %s yet.", filepath.Base(folder), p.Title, r.cfg.Machine),
		Flags:   flags,
	}
}

// Failure is a session that was started and didn't come up. It was stopped
// before this was returned; Output is the end of what its terminal showed,
// which is the agent's own start-up text, never a conversation (docs/07).
type Failure struct {
	Machine string
	Reason  string
	Output  []string
}

func (f Failure) Error() string {
	msg := fmt.Sprintf("On %s: %s It was stopped.", f.Machine, f.Reason)
	if len(f.Output) > 0 {
		msg += " Last output: " + strings.Join(f.Output, " | ")
	}

	return msg
}

// run starts cmd in a new window, inside a scope of its own, and waits for
// the agent to come up.
func (r *Runner) run(ctx context.Context, p Policy, cmd driver.Command, name string, trust bool) (Result, error) {
	if err := r.sys.StartTerminal(ctx); err != nil {
		return Result{}, err
	}

	id, err := shortID()
	if err != nil {
		return Result{}, err
	}

	unit := r.cfg.Prefix + "-session-" + id + ".scope"

	argv, err := r.sys.ScopeArgs(strings.TrimSuffix(unit, ".scope"), cmd.Argv)
	if err != nil {
		return Result{}, err
	}

	win, err := r.term.NewWindow(ctx, name, cmd.Dir, argv)
	if err != nil {
		return Result{}, err
	}

	r.cfg.Log.Info("session starting", "driver", p.Driver.Name(), "unit", unit, "window", win.ID, "folder", cmd.Dir)

	started, err := r.waitReady(ctx, p, win, cmd.Dir, trust)
	if err != nil {
		r.abandon(win, unit, cmd.Dir, err)
		return Result{}, err
	}

	started.Name = name

	rec := Record{
		ID: id, Unit: unit, Driver: p.Driver.Name(), SessionID: started.SessionID, Folder: cmd.Dir,
		Name: name, Window: win.ID, PID: win.PID, URL: started.URL, StartedAt: time.Now(),
	}

	if err := r.records.add(rec); err != nil {
		// The session is up and reachable; only stopping it from the phone
		// is lost, so it isn't failed for this.
		r.cfg.Log.Warn("couldn't record the started session", "unit", unit, "err", err)
	}

	r.cfg.Log.Info("session started", "driver", p.Driver.Name(), "unit", unit, "session_id", started.SessionID)

	res := Result{Started: started, ID: id, Folder: cmd.Dir, Window: win.ID}

	if r.cfg.OnStarted != nil {
		r.cfg.OnStarted(context.WithoutCancel(ctx), res)
	}

	return res, nil
}

// waitReady watches the window until the driver says the agent is up,
// answering its trust prompt when the person said to trust the folder.
func (r *Runner) waitReady(ctx context.Context, p Policy, win tmux.Window, folder string, trust bool) (driver.Started, error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.ReadyTimeout)
	defer cancel()

	var reason string

	var (
		answeredAt time.Time
		answers    int
	)

	for {
		if st := r.term.WindowState(ctx, win.ID); !st.Open || st.Dead {
			return driver.Started{}, r.failure(ctx, win, fmt.Sprintf("%s exited as it started (%s).", p.Title, orUnknown(st.Status)))
		}

		if screen, err := r.term.Screen(ctx, win.ID); err == nil {
			if shown, keys := p.Driver.TrustPrompt(screen); shown {
				switch {
				case !trust:
					// Trust read as given, and the agent asked anyway: fail
					// the same way as an untrusted folder (docs/04).
					return driver.Started{}, r.notTrusted(p, folder, nil)
				case keys == nil:
					return driver.Started{}, r.failure(ctx, win, p.Title+" asked whether to trust the folder, and agent-boot couldn't find its answer on the screen.")
				case answers < 3 && time.Since(answeredAt) > 2*time.Second:
					if err := r.term.Send(ctx, win.ID, keys...); err != nil {
						return driver.Started{}, err
					}

					answeredAt, answers = time.Now(), answers+1
				}
			}
		}

		started, err := p.Driver.Ready(win.PID)
		if err == nil {
			return started, nil
		}

		nr, ok := errors.AsType[driver.NotReady](err)
		if !ok {
			return driver.Started{}, err
		}

		reason = nr.Reason

		select {
		case <-ctx.Done():
			return driver.Started{}, r.failure(context.WithoutCancel(ctx), win, reason)
		case <-time.After(r.poll):
		}
	}
}

func orUnknown(s string) string {
	if s == "" {
		return "no exit status"
	}

	return s
}

// failure is reason with the end of the window's output.
func (r *Runner) failure(ctx context.Context, win tmux.Window, reason string) Failure {
	tail, _ := r.term.Tail(ctx, win.ID, 60)

	return Failure{Machine: r.cfg.Machine, Reason: reason, Output: lastLines(tail, 10)}
}

// lastLines keeps the last n lines worth reading: no blank lines, no lines
// of box drawing, each at most 200 characters.
func lastLines(text string, n int) []string {
	var out []string

	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.Trim(line, "─━│┃╭╮╰╯┌┐└┘ ") == "" {
			continue
		}

		if r := []rune(line); len(r) > 200 {
			line = string(r[:200]) + "…"
		}

		out = append(out, line)
	}

	return out[max(len(out)-n, 0):]
}

// abandon stops a session that didn't come up. A half-started session the
// phone can't reach is worse than a clear failure (docs/04).
func (r *Runner) abandon(win tmux.Window, unit, folder string, why error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if r.sys.Active(ctx, unit) {
		if err := r.sys.Stop(ctx, unit); err != nil {
			r.cfg.Log.Warn("couldn't stop a session that didn't come up", "unit", unit, "err", err)
		}
	}

	_ = r.term.Kill(ctx, win.ID)

	r.cfg.Log.Info("session didn't come up", "unit", unit, "folder", folder, "why", why.Error())
}

func shortID() (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}

	return hex.EncodeToString(b), nil
}

// realSystem is the user's systemd manager.
type realSystem struct {
	server tmux.Server
	unit   string
}

// StartTerminal makes sure the tmux server is up, as a transient unit of
// the user's manager, <prefix>-tmux.service. It is the manager's, not this
// process's, so restarting agent-boot never takes it down (docs/02,
// "Process model").
//
// Transient rather than an installed unit file: an update never reruns the
// installer, so a file would be missing on every machine that updated into
// this version, and a transient unit needs nothing on disk. It is started
// when a session needs it and ends with the user's manager.
func (s realSystem) StartTerminal(ctx context.Context) error {
	if s.server.Up(ctx) {
		return nil
	}

	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		return errors.New("tmux isn't installed on this machine: install it (apt install tmux) and try again")
	}

	props := []string{"Description=agent-boot's terminal server: the tmux holding every session's terminal"}
	if err := systemd.StartTransient(ctx, strings.TrimSuffix(s.unit, ".service"), props, s.server.ServerArgs(tmuxPath)); err != nil {
		return fmt.Errorf("starting the terminal server (%s) failed: %w", s.unit, err)
	}

	for range 50 {
		if s.server.Up(ctx) {
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}

	return fmt.Errorf("the terminal server (%s) started but doesn't answer on %s", s.unit, s.server.Socket)
}

func (s realSystem) ScopeArgs(unit string, argv []string) ([]string, error) {
	path, err := exec.LookPath("systemd-run")
	if err != nil {
		return nil, errors.New("systemd-run isn't installed on this machine")
	}

	return systemd.ScopeArgs(path, unit, argv), nil
}

func (s realSystem) Active(ctx context.Context, unit string) bool { return systemd.IsActive(ctx, unit) }
func (s realSystem) Stop(ctx context.Context, unit string) error  { return systemd.Stop(ctx, unit) }
