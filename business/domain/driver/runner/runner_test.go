package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jroedel/agent-boot/business/domain/companion"
	"github.com/jroedel/agent-boot/business/domain/driver"
	"github.com/jroedel/agent-boot/foundation/tmux"
)

// fakeDriver is an agent whose screens and readiness a test scripts.
type fakeDriver struct {
	trusted  bool
	sessions []driver.Session

	mu      sync.Mutex
	screens []string // shown in turn, one per look; the last one stays
	ready   bool     // Ready succeeds once the screens have run out
	readyAt int
	looks   int
}

func (f *fakeDriver) Name() string                                       { return "fake" }
func (f *fakeDriver) Check(context.Context) driver.Capabilities          { return driver.Capabilities{} }
func (f *fakeDriver) Sessions(context.Context) ([]driver.Session, error) { return f.sessions, nil }

func (f *fakeDriver) Running(context.Context) ([]string, error) {
	var ids []string

	for _, s := range f.sessions {
		if s.State == driver.Running {
			ids = append(ids, s.ID)
		}
	}

	return ids, nil
}

func (f *fakeDriver) FolderTrust(string) driver.Trust {
	if f.trusted {
		return driver.Trusted
	}

	return driver.NotTrusted
}

func (f *fakeDriver) FolderFlags(string) []driver.Flag {
	return []driver.Flag{{Code: "agent_config_runs_code", Source: "fake", Severity: driver.Warn, Message: "hooks"}}
}

func (f *fakeDriver) LaunchCommand(s driver.LaunchSpec) (driver.Command, error) {
	argv := []string{"agent", "--name", s.Name, "--mode", s.PermissionMode}
	for _, c := range s.Companions {
		argv = append(argv, "--with", c)
	}

	return driver.Command{Argv: argv, Dir: s.Folder}, nil
}

func (f *fakeDriver) ResumeCommand(s driver.ResumeSpec) (driver.Command, error) {
	return driver.Command{Argv: []string{"agent", "--resume", s.SessionID, "--mode", s.PermissionMode}, Dir: s.Folder}, nil
}

func (f *fakeDriver) Ready(int) (driver.Started, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.ready && f.looks >= f.readyAt {
		return driver.Started{SessionID: "s-new", URL: "https://example.test/s-new"}, nil
	}

	return driver.Started{}, driver.NotReady{Reason: "The fake didn't come up."}
}

func (f *fakeDriver) Companions() []string { return []string{"browser"} }

func (f *fakeDriver) TrustPrompt(screen string) (bool, []string) {
	if screen == "PROMPT" {
		return true, []string{"Down", "Enter"}
	}

	return false, nil
}

func (f *fakeDriver) screen() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.looks++
	if len(f.screens) == 0 {
		return ""
	}

	s := f.screens[0]
	if len(f.screens) > 1 {
		f.screens = f.screens[1:]
	}

	return s
}

// fakeTerm is a tmux whose windows are a map.
type fakeTerm struct {
	drv *fakeDriver

	mu     sync.Mutex
	argv   []string
	dir    string
	sent   [][]string
	killed []string
	dead   bool
}

func (t *fakeTerm) Up(context.Context) bool { return true }

func (t *fakeTerm) HasSession(context.Context) bool { return t.argv != nil }

func (t *fakeTerm) NewWindow(_ context.Context, _, dir string, argv []string) (tmux.Window, error) {
	t.argv, t.dir = argv, dir
	return tmux.Window{ID: "@7", PID: 4242}, nil
}

func (t *fakeTerm) Screen(context.Context, string) (string, error) { return t.drv.screen(), nil }

func (t *fakeTerm) Tail(context.Context, string, int) (string, error) {
	return "────────\n\nError: something broke\n\n", nil
}

func (t *fakeTerm) Send(_ context.Context, _ string, keys ...string) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.sent = append(t.sent, keys)

	return nil
}

func (t *fakeTerm) WindowState(context.Context, string) tmux.State {
	return tmux.State{Open: true, Dead: t.dead, Status: "status 1"}
}

func (t *fakeTerm) Kill(_ context.Context, w string) error {
	t.killed = append(t.killed, w)
	return nil
}

// fakeSys is a systemd whose scopes are a set.
type fakeSys struct {
	active  map[string]bool
	stopped []string
}

func (s *fakeSys) StartTerminal(context.Context) error { return nil }

func (s *fakeSys) ScopeArgs(unit string, argv []string) ([]string, error) {
	s.active[unit+".scope"] = true
	return append([]string{"scope", unit, "--"}, argv...), nil
}

func (s *fakeSys) Active(_ context.Context, unit string) bool { return s.active[unit] }

func (s *fakeSys) Stop(_ context.Context, unit string) error {
	s.stopped = append(s.stopped, unit)
	delete(s.active, unit)

	return nil
}

type rig struct {
	r      *Runner
	drv    *fakeDriver
	term   *fakeTerm
	sys    *fakeSys
	root   string
	folder string
}

func newRig(t *testing.T, drv *fakeDriver) *rig {
	t.Helper()

	root := t.TempDir()
	folder := filepath.Join(root, "app")

	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}

	r := New(Config{
		Machine:  "desk",
		StateDir: t.TempDir(),
		Roots:    []string{root},
		Folders: func(context.Context) ([]Folder, error) {
			return []Folder{{Path: folder, Flags: []driver.Flag{{Code: "secrets_present", Source: "folder", Severity: driver.Warn}}}}, nil
		},
		Drivers: map[string]Policy{"fake": {
			Driver: drv, Title: "Fake", AllowedModes: []string{"manual", "plan"}, DefaultMode: "manual",
		}},
		ReadyTimeout: 2 * time.Second,
	})

	rg := &rig{r: r, drv: drv, term: &fakeTerm{drv: drv}, sys: &fakeSys{active: map[string]bool{}}, root: root, folder: folder}
	r.term, r.sys, r.poll = rg.term, rg.sys, time.Millisecond

	return rg
}

func refusal(t *testing.T, err error) driver.Refused {
	t.Helper()

	ref, ok := errors.AsType[driver.Refused](err)
	if !ok {
		t.Fatalf("err = %v, want a refusal", err)
	}

	return ref
}

func TestALaunchRunsTheDriversCommandInAScopeAndRecordsIt(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: true, ready: true})

	res, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder})
	if err != nil {
		t.Fatal(err)
	}

	if res.SessionID != "s-new" || res.Name != "app" || res.URL == "" || res.Window != "@7" {
		t.Errorf("result = %+v", res)
	}

	argv := strings.Join(rg.term.argv, " ")
	if !strings.HasPrefix(argv, "scope agent-boot-session-") || !strings.HasSuffix(argv, "-- agent --name app --mode manual") {
		t.Errorf("argv = %s: the mode must always be passed, the default when none was asked for", argv)
	}

	if !rg.r.StartedSession("s-new") {
		t.Error("the session wasn't recorded")
	}

	started, _ := rg.r.Started(t.Context())
	if len(started) != 1 || started[0].Folder != rg.folder {
		t.Errorf("started = %+v", started)
	}
}

func TestALaunchIsOnlyForAListedFolderUnderARoot(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: true, ready: true})

	unlisted := filepath.Join(rg.root, "other")
	outside := t.TempDir()
	link := filepath.Join(rg.root, "escape")

	for _, dir := range []string{unlisted} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	for name, folder := range map[string]string{
		"relative":             "app",
		"missing":              filepath.Join(rg.root, "gone"),
		"not in the inventory": unlisted,
		"outside every root":   outside,
		"a symlink out":        link,
		"dot-dot":              rg.folder + "/../../" + filepath.Base(outside),
	} {
		_, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: folder})
		refusal(t, err)

		if rg.term.argv != nil {
			t.Fatalf("%s: something was started", name)
		}
	}
}

func TestASymlinkToAListedFolderIsThatFolder(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: true, ready: true})

	link := filepath.Join(rg.root, "app-link")
	if err := os.Symlink(rg.folder, link); err != nil {
		t.Fatal(err)
	}

	res, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: link})
	if err != nil {
		t.Fatal(err)
	}

	if want, _ := filepath.EvalSymlinks(rg.folder); res.Folder != want {
		t.Errorf("ran in %s, want the resolved folder %s", res.Folder, want)
	}
}

func TestNamesModesAndDriversAreChecked(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: true, ready: true})

	for _, req := range []Launch{
		{Driver: "fake", Name: "a;b"},
		{Driver: "fake", Name: strings.Repeat("x", 65)},
		{Driver: "fake", Name: "   "},
		{Driver: "fake", Name: "$(id)"},
		{Driver: "fake", PermissionMode: "bypassPermissions"},
		{Driver: "other"},
	} {
		req.Folder = rg.folder
		refusal(t, func() error { _, err := rg.r.Launch(t.Context(), req); return err }())
	}

	if rg.term.argv != nil {
		t.Error("something was started")
	}
}

func TestAnUntrustedFolderIsRefusedWithItsFlagsBeforeAnythingStarts(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: false, ready: true})

	_, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder})

	ref := refusal(t, err)
	if ref.Code != "folder_not_trusted" || ref.Message != "app isn't trusted by Fake on desk yet." {
		t.Errorf("refusal = %+v", ref)
	}

	if len(ref.Flags) != 1 || ref.Flags[0].Code != "secrets_present" {
		t.Errorf("flags = %+v, want the inventory's", ref.Flags)
	}

	if rg.term.argv != nil {
		t.Error("something was started")
	}
}

func TestTrustFromThePhoneCanBeSwitchedOff(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: false, ready: true})

	_, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder, TrustFolder: true, FromPhone: true})
	if ref := refusal(t, err); ref.Code != "" || !strings.Contains(ref.Message, "at the desk") {
		t.Errorf("refusal = %+v", ref)
	}
}

func TestWithTrustTheAgentsPromptIsAnswered(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: false, ready: true, readyAt: 3, screens: []string{"PROMPT", "PROMPT", "", ""}})

	if _, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder, TrustFolder: true}); err != nil {
		t.Fatal(err)
	}

	if len(rg.term.sent) != 1 || strings.Join(rg.term.sent[0], " ") != "Down Enter" {
		t.Errorf("sent %v: the prompt should be answered once, not on every look", rg.term.sent)
	}
}

func TestAPromptNobodyAgreedToStopsTheSession(t *testing.T) {
	// Trust read as given, and the agent asked anyway.
	rg := newRig(t, &fakeDriver{trusted: true, ready: true, readyAt: 99, screens: []string{"PROMPT"}})

	_, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder})
	if ref := refusal(t, err); ref.Code != "folder_not_trusted" {
		t.Errorf("refusal = %+v", ref)
	}

	if len(rg.sys.stopped) != 1 || !slices.Equal(rg.term.killed, []string{"@7"}) {
		t.Errorf("stopped %v, killed %v: the session should be stopped and its window closed", rg.sys.stopped, rg.term.killed)
	}

	if rg.r.StartedSession("s-new") {
		t.Error("a session that never came up was recorded")
	}
}

func TestASessionThatNeverComesUpIsStoppedWithItsLastOutput(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: true, ready: false})
	rg.r.cfg.ReadyTimeout = 50 * time.Millisecond

	_, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder})

	fail, ok := errors.AsType[Failure](err)
	if !ok {
		t.Fatalf("err = %v, want a Failure", err)
	}

	if fail.Reason != "The fake didn't come up." || !slices.Equal(fail.Output, []string{"Error: something broke"}) {
		t.Errorf("failure = %+v", fail)
	}

	if !strings.HasPrefix(err.Error(), "On desk: ") || len(rg.sys.stopped) != 1 {
		t.Errorf("err = %q, stopped %v", err, rg.sys.stopped)
	}
}

func TestAnAgentThatExitsAtOnceFailsAtOnce(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: true, ready: false})
	rg.term.dead = true
	rg.r.cfg.ReadyTimeout = time.Hour

	_, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder})
	if fail, ok := errors.AsType[Failure](err); !ok || !strings.Contains(fail.Reason, "exited as it started (status 1)") {
		t.Errorf("err = %v", err)
	}
}

func TestStopIsOnlyForSessionsStartedHere(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: true, ready: true})

	if _, err := rg.r.Stop(t.Context(), "s-desk"); err == nil {
		t.Fatal("a session agent-boot didn't start was stopped")
	}

	if _, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder, Name: "mine"}); err != nil {
		t.Fatal(err)
	}

	rec, err := rg.r.Stop(t.Context(), "mine")
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(rg.sys.stopped, []string{rec.Unit}) || rg.r.StartedSession("s-new") {
		t.Errorf("stopped %v; still recorded: %v", rg.sys.stopped, rg.r.StartedSession("s-new"))
	}
}

func TestAResumeRunsInTheSessionsOwnFolderAndChecksTrustAgain(t *testing.T) {
	id := "0b5c1e2a-3f4d-4e6a-9b7c-8d9e0f1a2b3c"
	drv := &fakeDriver{trusted: true, ready: true}
	rg := newRig(t, drv)
	drv.sessions = []driver.Session{
		{ID: id, Folder: rg.folder, State: driver.Resumable},
		{ID: "running-one", Folder: rg.folder, State: driver.Running},
		{ID: "moved", Folder: filepath.Join(rg.root, "deleted"), State: driver.Resumable},
	}

	res, err := rg.r.Resume(t.Context(), Resume{Driver: "fake", SessionID: id})
	if err != nil {
		t.Fatal(err)
	}

	if want, _ := filepath.EvalSymlinks(rg.folder); rg.term.dir != want || res.Folder != want {
		t.Errorf("resumed in %s", rg.term.dir)
	}

	for _, bad := range []string{"running-one", "moved", "unknown"} {
		refusal(t, func() error { _, err := rg.r.Resume(t.Context(), Resume{Driver: "fake", SessionID: bad}); return err }())
	}

	drv.trusted = false

	_, err = rg.r.Resume(t.Context(), Resume{Driver: "fake", SessionID: id})
	if ref := refusal(t, err); ref.Code != "folder_not_trusted" || len(ref.Flags) == 0 {
		t.Errorf("refusal = %+v", ref)
	}
}

func TestDefaultNamesAreValid(t *testing.T) {
	for base, want := range map[string]string{
		"app":                   "app",
		"my app (copy)":         "my app -copy-",
		"日本":                    "--",
		strings.Repeat("a", 80): strings.Repeat("a", 64),
	} {
		if got := defaultName(base); got != want || !ValidName(got) {
			t.Errorf("defaultName(%q) = %q, want %q", base, got, want)
		}
	}
}

func TestLastLinesKeepsWhatIsWorthReading(t *testing.T) {
	got := lastLines("a\n\n────\n│ │\nb\n"+strings.Repeat("x", 300)+"\nc", 3)
	if len(got) != 3 || got[0] != "b" || len([]rune(got[1])) != 201 || got[2] != "c" {
		t.Errorf("got %q", got)
	}
}

func TestAttachNeedsASession(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: true, ready: true})

	if _, err := rg.r.AttachTarget(t.Context(), ""); err == nil {
		t.Error("attach went ahead with no session")
	}

	res, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder})
	if err != nil {
		t.Fatal(err)
	}

	if w, err := rg.r.AttachTarget(t.Context(), res.ID); err != nil || w != "@7" {
		t.Errorf("window %q, err %v", w, err)
	}
}

func TestOnStartedHearsOfEverySessionThatCameUp(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: true, ready: true})

	var heard []Result
	rg.r.cfg.OnStarted = func(_ context.Context, res Result) { heard = append(heard, res) }

	res, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder})
	if err != nil {
		t.Fatal(err)
	}

	if len(heard) != 1 || heard[0].ID != res.ID || res.ID == "" {
		t.Errorf("heard %+v for %+v", heard, res)
	}
}

// fakeCompanion is a companion that is, or isn't, to be had.
type fakeCompanion struct {
	problem string
	ensured int
}

func (c *fakeCompanion) Name() string { return "browser" }

func (c *fakeCompanion) Check(context.Context) companion.Availability {
	return companion.Availability{Available: c.problem == "", Reason: c.problem}
}

func (c *fakeCompanion) Ensure(context.Context) error {
	if c.problem != "" {
		return companion.Unavailable{Reason: c.problem}
	}

	c.ensured++

	return nil
}

func TestACompanionIsMadeReadyBeforeTheAgentStarts(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: true, ready: true})
	c := &fakeCompanion{}
	rg.r.cfg.Companions = map[string]companion.Companion{"browser": c}

	if _, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder, Companions: []string{"browser"}}); err != nil {
		t.Fatal(err)
	}

	if c.ensured != 1 || !strings.HasSuffix(strings.Join(rg.term.argv, " "), "--with browser") {
		t.Errorf("ensured %d times; argv %q", c.ensured, rg.term.argv)
	}
}

func TestACompanionThatCantBeHadFailsTheLaunchBeforeItStarts(t *testing.T) {
	for name, companions := range map[string]map[string]companion.Companion{
		"not enabled": {},
		"unavailable": {"browser": &fakeCompanion{problem: "Nobody is logged into the desktop on desk."}},
	} {
		rg := newRig(t, &fakeDriver{trusted: true, ready: true})
		rg.r.cfg.Companions = companions

		_, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder, Companions: []string{"browser"}})
		ref := refusal(t, err)

		if name == "unavailable" && ref.Message != "Nobody is logged into the desktop on desk." {
			t.Errorf("%s: %q", name, ref.Message)
		}

		if rg.term.argv != nil {
			t.Errorf("%s: the agent was started anyway", name)
		}
	}

	rg := newRig(t, &fakeDriver{trusted: true, ready: true})
	if _, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder, Companions: []string{"printer"}}); err == nil {
		t.Error("a companion the driver can't use was accepted")
	}
}

func TestAnOpeningPromptReachesTheDriverAsOneArgument(t *testing.T) {
	var got string

	drv := &promptDriver{fakeDriver: &fakeDriver{trusted: true, ready: true}, seen: &got}
	rg := newRig(t, drv.fakeDriver)
	rg.r.cfg.Drivers["fake"] = Policy{Driver: drv, Title: "Fake", AllowedModes: []string{"manual"}, DefaultMode: "manual"}

	prompt := "fix the flaky test;\n-- and $(nothing) else;  \n"

	if _, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder, Prompt: prompt}); err != nil {
		t.Fatal(err)
	}

	// Trailing space dropped, and a space put back after the final ";" so
	// that tmux doesn't read it as the end of a command.
	if got != "fix the flaky test;\n-- and $(nothing) else; " {
		t.Errorf("prompt = %q", got)
	}
}

// promptDriver remembers the prompt it was given.
type promptDriver struct {
	*fakeDriver
	seen *string
}

func (d *promptDriver) LaunchCommand(s driver.LaunchSpec) (driver.Command, error) {
	*d.seen = s.Prompt
	return d.fakeDriver.LaunchCommand(s)
}

func TestOpeningPromptsAreChecked(t *testing.T) {
	rg := newRig(t, &fakeDriver{trusted: true, ready: true})

	for name, req := range map[string]Launch{
		"from the phone, not allowed": {Prompt: "go", FromPhone: true},
		"too long":                    {Prompt: strings.Repeat("x", MaxPromptBytes+1)},
		"an escape sequence":          {Prompt: "hi \x1b[2J"},
		"a NUL":                       {Prompt: "a\x00b"},
		"not UTF-8":                   {Prompt: "\xff\xfe"},
	} {
		req.Driver, req.Folder = "fake", rg.folder

		_, err := rg.r.Launch(t.Context(), req)
		if _, ok := errors.AsType[driver.Refused](err); !ok {
			t.Errorf("%s: err = %v, want a refusal", name, err)
		}
	}

	if rg.term.argv != nil {
		t.Error("something was started")
	}

	p := rg.r.cfg.Drivers["fake"]
	p.AllowOpeningPrompt = true
	rg.r.cfg.Drivers["fake"] = p

	for _, prompt := range []string{"from the phone, allowed", strings.Repeat("é", MaxPromptBytes/2), "tabs\tand\nnewlines", "   "} {
		if _, err := rg.r.Launch(t.Context(), Launch{Driver: "fake", Folder: rg.folder, Prompt: prompt, FromPhone: true}); err != nil {
			t.Errorf("%.20q: %v", prompt, err)
		}
	}
}
