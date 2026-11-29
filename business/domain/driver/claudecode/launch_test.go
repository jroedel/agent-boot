package claudecode

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jroedel/agent-boot/business/domain/driver"
)

// installClaude puts an executable claude where its installer would, and
// empties PATH so that the machine's own claude is never found instead.
func (f *fixture) installClaude() string {
	f.t.Helper()
	f.t.Setenv("PATH", "")

	path := f.write(".local/bin/claude", "#!/bin/sh\n")
	if err := os.Chmod(path, 0o755); err != nil {
		f.t.Fatal(err)
	}

	return path
}

func TestTheLaunchCommandAlwaysNamesTheMode(t *testing.T) {
	f := newFixture(t)
	claude := f.installClaude()

	cmd, err := f.driver(true).LaunchCommand(driver.LaunchSpec{Folder: "/work/app", Name: "app", PermissionMode: "manual"})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{claude, "--remote-control", "app", "--permission-mode", "manual", "--no-chrome"}
	if !slices.Equal(cmd.Argv, want) || cmd.Dir != "/work/app" {
		t.Errorf("got %q in %s", cmd.Argv, cmd.Dir)
	}
}

// Claude in Chrome is always on or off by the request, never by the
// machine's own /chrome setting.
func TestTheBrowserIsAlwaysSaidOneWayOrTheOther(t *testing.T) {
	f := newFixture(t)
	f.installClaude()
	d := f.driver(true)

	cmd, err := d.LaunchCommand(driver.LaunchSpec{Folder: "/work/app", Name: "app", PermissionMode: "manual", Companions: []string{"browser"}})
	if err != nil || cmd.Argv[len(cmd.Argv)-1] != "--chrome" || slices.Contains(cmd.Argv, "--no-chrome") {
		t.Errorf("with the browser: %q, %v", cmd.Argv, err)
	}

	if _, err := d.LaunchCommand(driver.LaunchSpec{Folder: "/work/app", Name: "app", PermissionMode: "manual", Companions: []string{"printer"}}); err == nil {
		t.Error("an unknown companion was accepted")
	}
}

func TestAResumeNamesTheSessionAndRefusesAnythingElse(t *testing.T) {
	f := newFixture(t)
	f.installClaude()
	d := f.driver(true)

	id := "0b5c1e2a-3f4d-4e6a-9b7c-8d9e0f1a2b3c"

	cmd, err := d.ResumeCommand(driver.ResumeSpec{SessionID: id, Folder: "/work/app", Name: "app", PermissionMode: "plan"})
	if err != nil {
		t.Fatal(err)
	}

	if got := strings.Join(cmd.Argv[1:], " "); got != "--remote-control app --permission-mode plan --no-chrome --resume "+id {
		t.Errorf("argv = %s", got)
	}

	for _, bad := range []string{"", "--help", id + ";", "0B5C1E2A-3F4D-4E6A-9B7C-8D9E0F1A2B3C", "../../etc/passwd"} {
		if _, err := d.ResumeCommand(driver.ResumeSpec{SessionID: bad, Folder: "/work/app", Name: "app", PermissionMode: "plan"}); err == nil {
			t.Errorf("session ID %q was accepted", bad)
		}
	}
}

func TestAModeTheInstalledClaudeDoesntKnowIsRefused(t *testing.T) {
	f := newFixture(t)
	f.installClaude()
	d := f.driver(true)
	d.version.modes = []string{"manual", "plan"}

	_, err := d.LaunchCommand(driver.LaunchSpec{Folder: "/work/app", Name: "app", PermissionMode: "acceptEdits"})
	if _, ok := errors.AsType[driver.Refused](err); !ok {
		t.Errorf("err = %v, want a refusal", err)
	}
}

func TestModesAreReadFromTheHelp(t *testing.T) {
	help := `  --permission-mode <mode>              Permission mode to use for the session
                                        (choices: "acceptEdits", "auto",
                                        "bypassPermissions", "manual",
                                        "dontAsk", "plan")
  --plugin-dir <path>                   Load plugins (default: [])`

	got := modesFrom(help)
	if strings.Join(got, ",") != "acceptEdits,auto,bypassPermissions,manual,dontAsk,plan" {
		t.Errorf("modes = %v", got)
	}

	if modesFrom("no such option") != nil {
		t.Error("modes found in help without them")
	}
}

func TestReadyWaitsForRemoteControl(t *testing.T) {
	f := newFixture(t)
	d := f.driver(true)

	if _, err := d.Ready(4242); !isNotReady(err, "didn't come up") {
		t.Errorf("no file: %v", err)
	}

	f.write(".claude/sessions/4242.json", `{"pid":4242,"sessionId":"s-1","cwd":"/work/app","startedAt":1795900000000}`)

	if _, err := d.Ready(4242); !isNotReady(err, "without Remote Control") {
		t.Errorf("no bridge: %v", err)
	}

	f.write(".claude/sessions/4242.json", `{"pid":4242,"sessionId":"s-1","cwd":"/work/app","startedAt":1795900000000,"bridgeSessionId":"session_01abc","name":"something-else"}`)

	s, err := d.Ready(4242)
	if err != nil {
		t.Fatal(err)
	}

	if s.SessionID != "s-1" || s.URL != "https://claude.ai/code/session_01abc" || s.StartedAt.UnixMilli() != 1795900000000 {
		t.Errorf("got %+v", s)
	}
}

func isNotReady(err error, says string) bool {
	nr, ok := errors.AsType[driver.NotReady](err)
	return ok && strings.Contains(nr.Reason, says)
}

// The screen in testdata was recorded from Claude Code 2.1.332 in an
// untrusted folder, with the folder's path replaced. Its cursor starts on
// "No, exit".
func TestTheRecordedTrustPromptIsAnsweredYes(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "trust-prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}

	d := newFixture(t).driver(true)

	shown, keys := d.TrustPrompt(string(b))
	if !shown || strings.Join(keys, " ") != "Down Enter" {
		t.Errorf("shown=%v keys=%v", shown, keys)
	}

	// After one Down, the cursor is on the answer.
	moved := strings.Replace(strings.Replace(string(b), "❯ No, exit", "  No, exit", 1), "  Yes, I trust", "❯ Yes, I trust", 1)
	if shown, keys := d.TrustPrompt(moved); !shown || strings.Join(keys, " ") != "Enter" {
		t.Errorf("cursor on yes: shown=%v keys=%v", shown, keys)
	}
}

func TestAnOlderNumberedTrustPromptIsAnswered(t *testing.T) {
	screen := ` Do you trust the files in this folder?

 /work/app

 ❯ 1. Yes, proceed
   2. No, exit
`

	if shown, keys := newFixture(t).driver(true).TrustPrompt(screen); !shown || strings.Join(keys, " ") != "Enter" {
		t.Errorf("shown=%v keys=%v", shown, keys)
	}
}

func TestATrustPromptWithoutAnAnswerIsShownButNotAnswered(t *testing.T) {
	screen := " Quick safety check: Is this a project you created or one you trust?\n\n ❯ Maybe\n   Never\n"

	if shown, keys := newFixture(t).driver(true).TrustPrompt(screen); !shown || keys != nil {
		t.Errorf("shown=%v keys=%v", shown, keys)
	}
}

func TestAnOrdinaryScreenIsNoTrustPrompt(t *testing.T) {
	screen := "╭───────╮\n│ ✻ Welcome to Claude Code │\n╰───────╯\n\n> Try \"Yes, I trust this folder\"\n"

	if shown, _ := newFixture(t).driver(true).TrustPrompt(screen); shown {
		t.Error("a screen without the question was taken for the prompt")
	}
}

func TestTheOpeningPromptComesLastAfterDashDash(t *testing.T) {
	f := newFixture(t)
	f.installClaude()
	d := f.driver(true)

	cmd, err := d.LaunchCommand(driver.LaunchSpec{Folder: "/work/app", Name: "app", PermissionMode: "plan", Prompt: "--help me fix it"})
	if err != nil {
		t.Fatal(err)
	}

	if n := len(cmd.Argv); cmd.Argv[n-2] != "--" || cmd.Argv[n-1] != "--help me fix it" {
		t.Errorf("argv = %q", cmd.Argv)
	}

	id := "0b5c1e2a-3f4d-4e6a-9b7c-8d9e0f1a2b3c"

	cmd, _ = d.ResumeCommand(driver.ResumeSpec{SessionID: id, Folder: "/work/app", Name: "app", PermissionMode: "plan", Prompt: "carry on"})
	if got := strings.Join(cmd.Argv[len(cmd.Argv)-4:], " "); got != "--resume "+id+" -- carry on" {
		t.Errorf("resume argv ends %q", got)
	}

	cmd, _ = d.LaunchCommand(driver.LaunchSpec{Folder: "/work/app", Name: "app", PermissionMode: "plan"})
	if slices.Contains(cmd.Argv, "--") {
		t.Errorf("no prompt, but argv = %q", cmd.Argv)
	}
}

// TestLoggedInIsClaudeCodesOwnAnswer runs a claude that answers `auth status`
// as 2.1.332 does, email and all, and then one that is logged out.
func TestLoggedInIsClaudeCodesOwnAnswer(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   bool
	}{
		{`{"loggedIn": true, "authMethod": "claude.ai", "email": "someone@example.com"}`, true},
		{`{"loggedIn": false}`, false},
		{`not json`, false},
	} {
		f := newFixture(t)
		claude := f.installClaude()

		script := "#!/bin/sh\ncase \"$1\" in\n--version) echo '2.1.332 (Claude Code)' ;;\nauth) echo '" + tc.status + "' ;;\nesac\n"
		if err := os.WriteFile(claude, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}

		caps := New(Config{Home: f.home}).Check(t.Context())
		if caps.LoggedIn != tc.want || caps.Version != "2.1.332" {
			t.Errorf("%s: %+v", tc.status, caps)
		}

		if !tc.want && !strings.Contains(caps.Problem, "isn't logged in") {
			t.Errorf("%s: problem = %q", tc.status, caps.Problem)
		}
	}
}
