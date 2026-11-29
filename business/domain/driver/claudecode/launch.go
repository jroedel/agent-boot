package claudecode

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jroedel/agent-boot/business/domain/driver"
)

// LaunchCommand is `claude --remote-control <name> --permission-mode <mode>`
// in the folder (docs/04, "Launch"). The mode is always passed: without it,
// Remote Control turns on auto mode, which is wider than the machine allows.
func (d *Driver) LaunchCommand(spec driver.LaunchSpec) (driver.Command, error) {
	argv, err := d.command(spec.Name, spec.PermissionMode, spec.Companions)
	if err != nil {
		return driver.Command{}, err
	}

	return driver.Command{Argv: withPrompt(argv, spec.Prompt), Dir: spec.Folder}, nil
}

// ResumeCommand is the launch command with --resume <id>, in the session's
// own recorded folder (docs/04, "Resume").
func (d *Driver) ResumeCommand(spec driver.ResumeSpec) (driver.Command, error) {
	if !validSessionID(spec.SessionID) {
		return driver.Command{}, driver.Refusef("%q isn't a Claude Code session ID.", spec.SessionID)
	}

	argv, err := d.command(spec.Name, spec.PermissionMode, spec.Companions)
	if err != nil {
		return driver.Command{}, err
	}

	return driver.Command{Argv: withPrompt(append(argv, "--resume", spec.SessionID), spec.Prompt), Dir: spec.Folder}, nil
}

// Companions are what Claude Code can have beside it: a browser, through
// Claude in Chrome.
func (d *Driver) Companions() []string { return []string{"browser"} }

func (d *Driver) command(name, mode string, companions []string) ([]string, error) {
	path, ok := d.claudePath()
	if !ok {
		return nil, driver.Refusef("Claude Code isn't installed for this user: there is no claude on the service's PATH or in ~/.local/bin.")
	}

	if name == "" || mode == "" {
		// The runner always sets both; an empty one is a bug, not a request.
		return nil, errors.New("a Claude Code session needs a name and a permission mode")
	}

	if known := d.knownModes(); len(known) > 0 && !slices.Contains(known, mode) {
		return nil, driver.Refusef("The installed Claude Code doesn't know the permission mode %q; it knows %s.", mode, strings.Join(known, ", "))
	}

	// Always one or the other: without --chrome a session has no browser
	// tools when Claude Code's own /chrome setting is off, and the
	// machine's setting should never decide (docs/04, "Tested").
	chrome := "--no-chrome"

	for _, c := range companions {
		if c != "browser" {
			return nil, driver.Refusef("Claude Code can't use a %q.", c)
		}

		chrome = "--chrome"
	}

	return []string{path, "--remote-control", name, "--permission-mode", mode, chrome}, nil
}

// withPrompt adds the opening prompt as Claude Code's positional argument,
// after "--", so that a prompt beginning with a dash is a prompt and never an
// option. The session starts interactive, with the prompt as its first
// message (or, resumed, its next one).
func withPrompt(argv []string, prompt string) []string {
	if prompt == "" {
		return argv
	}

	return append(argv, "--", prompt)
}

// validSessionID is a session ID as Claude Code makes them: a UUID. Anything
// else is refused before it gets near a command line.
func validSessionID(id string) bool {
	if len(id) != 36 {
		return false
	}

	for i, c := range id {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
		default:
			return false
		}
	}

	return true
}

// claudePath finds the claude program: on PATH first, then where its
// installer puts it. A user unit's PATH is the systemd manager's, which on a
// machine nobody has logged into may lack ~/.local/bin.
func (d *Driver) claudePath() (string, bool) {
	if p, err := exec.LookPath("claude"); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs, true
		}
	}

	for _, p := range []string{
		filepath.Join(d.cfg.Home, ".local", "bin", "claude"),
		filepath.Join(d.cfg.Home, ".claude", "local", "claude"),
	} {
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return p, true
		}
	}

	return "", false
}

// Ready reads ~/.claude/sessions/<pid>.json: the session is up once that
// file exists and shows Remote Control attached (docs/04, "Launch"). It is
// matched by PID, never by name, because the name in the file is Claude
// Code's own and differed from the one given in testing.
func (d *Driver) Ready(pid int) (driver.Started, error) {
	b, err := os.ReadFile(filepath.Join(d.claudeDir(), "sessions", strconv.Itoa(pid)+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return driver.Started{}, driver.NotReady{Reason: "Claude Code started but didn't come up."}
	}

	if err != nil {
		return driver.Started{}, err
	}

	var ls liveSession
	if json.Unmarshal(b, &ls) != nil || ls.SessionID == "" {
		// Being written; the next look will do.
		return driver.Started{}, driver.NotReady{Reason: "Claude Code started but didn't come up."}
	}

	if ls.BridgeSessionID == "" {
		return driver.Started{}, driver.NotReady{Reason: "The session started without Remote Control."}
	}

	return driver.Started{
		SessionID: ls.SessionID,
		URL:       "https://claude.ai/code/" + ls.BridgeSessionID,
		StartedAt: fromMillis(ls.StartedAt),
	}, nil
}

// The trust prompt, as Claude Code 2.1.332 draws it (testdata/
// trust-prompt.txt). The question has been worded differently in older
// versions; either wording is recognised, and the answer is found by its
// label, not by its position, because the default choice is "No, exit".
var (
	trustQuestions = []string{"Quick safety check", "Do you trust the files in this folder"}
	trustYes       = []string{"Yes, I trust this folder", "Yes, proceed"}
)

const cursor = "❯"

// TrustPrompt reports whether screen shows Claude Code's trust prompt, and
// the keys that move its cursor to "Yes, I trust this folder" and confirm.
func (d *Driver) TrustPrompt(screen string) (bool, []string) {
	lines := strings.Split(screen, "\n")

	question := slices.ContainsFunc(lines, func(l string) bool {
		return slices.ContainsFunc(trustQuestions, func(q string) bool { return strings.Contains(l, q) })
	})

	yes, at := -1, -1

	for i, l := range lines {
		t := strings.TrimSpace(l)
		label := strings.TrimSpace(strings.TrimPrefix(t, cursor))

		// Options may be numbered ("2. Yes, …") in some versions.
		if n, rest, ok := strings.Cut(label, ". "); ok && isDigits(n) {
			label = rest
		}

		if slices.Contains(trustYes, label) {
			yes = i
		}

		if strings.HasPrefix(t, cursor) {
			at = i
		}
	}

	if !question {
		return false, nil
	}

	if yes < 0 || at < 0 || max(yes-at, at-yes) > 4 {
		return true, nil
	}

	move := "Down"
	if yes < at {
		move = "Up"
	}

	var keys []string
	for range max(yes-at, at-yes) {
		keys = append(keys, move)
	}

	return true, append(keys, "Enter")
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// knownModes are the permission modes the installed claude accepts, read
// from its --help once with its version (docs/04, "Permission modes"), so
// that a mode it doesn't know is refused in a sentence rather than failing
// on the screen. Nil when that couldn't be read; then nothing is refused
// here, and the runner's allowlist still applies.
func (d *Driver) knownModes() []string {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.version.modes
}

// modesFrom reads the choices of --permission-mode from claude --help:
//
//	--permission-mode <mode>   Permission mode to use for the session
//	                           (choices: "acceptEdits", "auto", ...
//	                           "dontAsk", "plan")
func modesFrom(help string) []string {
	_, after, ok := strings.Cut(help, "--permission-mode")
	if !ok {
		return nil
	}

	_, after, ok = strings.Cut(after, "(choices:")
	if !ok {
		return nil
	}

	list, _, ok := strings.Cut(after, ")")
	if !ok {
		return nil
	}

	var modes []string

	for m := range strings.SplitSeq(list, ",") {
		if m = strings.Trim(strings.TrimSpace(m), `"`); m != "" {
			modes = append(modes, m)
		}
	}

	return modes
}
