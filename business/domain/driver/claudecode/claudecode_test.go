package claudecode

// Every file here is written by hand, in the shapes Claude Code 2.1.332 uses.
// Never copy a real ~/.claude into a test: this repository is public, and a
// transcript is a conversation.

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jroedel/agent-boot/business/domain/driver"
)

type fixture struct {
	t    *testing.T
	home string
	proc string
	now  time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	f := &fixture{t: t, home: t.TempDir(), proc: t.TempDir(), now: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
	for _, d := range []string{".claude/sessions", ".claude/projects"} {
		if err := os.MkdirAll(filepath.Join(f.home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	return f
}

func (f *fixture) write(rel, body string) string {
	f.t.Helper()

	path := filepath.Join(f.home, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		f.t.Fatal(err)
	}

	return path
}

// transcript writes a transcript for id in cwd, last touched at modified.
func (f *fixture) transcript(id, cwd string, modified time.Time, lines ...string) {
	f.t.Helper()

	enc := strings.ReplaceAll(cwd, "/", "-")
	head := fmt.Sprintf(`{"type":"user","cwd":%q,"gitBranch":"main","timestamp":"2026-11-27T09:00:00.000Z","sessionId":%q,"message":{"role":"user","content":"(not read)"}}`, cwd, id)
	path := f.write(filepath.Join(".claude/projects", enc, id+".jsonl"), strings.Join(append([]string{head}, lines...), "\n")+"\n")

	if err := os.Chtimes(path, modified, modified); err != nil {
		f.t.Fatal(err)
	}
}

// process makes /proc/<pid>/stat say the process started at start.
func (f *fixture) process(pid int, start string) {
	f.t.Helper()

	dir := filepath.Join(f.proc, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}

	// The command name holds a space and a parenthesis on purpose.
	fields := []string{"S", "1", "1", "1", "0", "-1", "4194560", "0", "0", "0", "0", "0", "0", "0", "0", "20", "0", "1", "0", start, "0"}
	stat := fmt.Sprintf("%d (claude (x)) %s\n", pid, strings.Join(fields, " "))

	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) driver(sendTitles bool) *Driver {
	return New(Config{
		Home: f.home, Proc: f.proc, ResumableMaxAge: 30 * 24 * time.Hour, SendTitles: sendTitles,
		Now: func() time.Time { return f.now },
	})
}

func byID(t *testing.T, sessions []driver.Session) map[string]driver.Session {
	t.Helper()

	m := make(map[string]driver.Session, len(sessions))
	for _, s := range sessions {
		m[s.ID] = s
	}

	return m
}

func TestAResumableSessionComesFromItsTranscript(t *testing.T) {
	f := newFixture(t)
	f.transcript("s-1", "/work/app", f.now.Add(-2*time.Hour),
		`{"type":"ai-title","aiTitle":"Model's title","sessionId":"s-1"}`,
		`{"type":"assistant","cwd":"/work/app","gitBranch":"feature","timestamp":"2026-11-28T09:00:00.000Z","message":{"content":"(not read)"}}`,
		`{"type":"custom-title","customTitle":"Fix the flaky test","sessionId":"s-1"}`,
		`{"type":"ai-title","aiTitle":"A later model title","sessionId":"s-1"}`,
	)

	sessions, err := f.driver(true).Sessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	s, ok := byID(t, sessions)["s-1"]
	if !ok {
		t.Fatalf("no session s-1 in %+v", sessions)
	}

	if s.State != driver.Resumable || s.Folder != "/work/app" || s.Driver != Name {
		t.Errorf("got %+v", s)
	}

	if s.Title != "Fix the flaky test" {
		t.Errorf("title = %q: a person's title beats the model's", s.Title)
	}

	if s.Branch != "feature" {
		t.Errorf("branch = %q, want the newest one", s.Branch)
	}

	if !s.LastActivityAt.Equal(f.now.Add(-2 * time.Hour)) {
		t.Errorf("last activity = %v, want the file's time", s.LastActivityAt)
	}
}

func TestTitlesCanBeLeftOut(t *testing.T) {
	f := newFixture(t)
	f.transcript("s-1", "/work/app", f.now, `{"type":"custom-title","customTitle":"Private","sessionId":"s-1"}`)

	sessions, _ := f.driver(false).Sessions(t.Context())
	if got := byID(t, sessions)["s-1"].Title; got != "" {
		t.Errorf("title %q sent with send_titles off", got)
	}
}

func TestOldSessionsAreNotResumable(t *testing.T) {
	f := newFixture(t)
	f.transcript("old", "/work/app", f.now.Add(-31*24*time.Hour))
	f.transcript("new", "/work/app", f.now.Add(-29*24*time.Hour))

	sessions, _ := f.driver(true).Sessions(t.Context())
	got := byID(t, sessions)

	if _, ok := got["old"]; ok {
		t.Error("a 31-day-old session was listed")
	}

	if _, ok := got["new"]; !ok {
		t.Error("a 29-day-old session was not listed")
	}
}

func TestARunningSessionIsNotAlsoResumable(t *testing.T) {
	f := newFixture(t)
	f.process(4242, "1000")
	f.write(".claude/sessions/4242.json", `{"pid":4242,"sessionId":"s-run","cwd":"/work/app","startedAt":1795900000000,"updatedAt":1795903600000,"status":"busy","bridgeSessionId":"session_abc","procStart":"1000","kind":"interactive"}`)
	f.transcript("s-run", "/work/app", f.now, `{"type":"custom-title","customTitle":"Running one","sessionId":"s-run"}`)

	sessions, _ := f.driver(true).Sessions(t.Context())
	if len(sessions) != 1 {
		t.Fatalf("got %d sessions, want 1: %+v", len(sessions), sessions)
	}

	s := sessions[0]
	if s.State != driver.Running || s.Status != "busy" || !s.RemoteControl {
		t.Errorf("got %+v", s)
	}

	if s.Title != "Running one" || s.Branch != "main" {
		t.Errorf("the transcript's title and branch were not added: %+v", s)
	}

	if !s.StartedAt.Equal(time.UnixMilli(1795900000000)) {
		t.Errorf("started at %v", s.StartedAt)
	}
}

// A session file left by a crash, whose PID now belongs to another process,
// is not a running session.
func TestAReusedPIDIsNotARunningSession(t *testing.T) {
	f := newFixture(t)
	f.process(4242, "9999")
	f.write(".claude/sessions/4242.json", `{"pid":4242,"sessionId":"s-gone","cwd":"/work/app","procStart":"1000"}`)
	f.write(".claude/sessions/5555.json", `{"pid":5555,"sessionId":"s-dead","cwd":"/work/app","procStart":"1000"}`)

	sessions, _ := f.driver(true).Sessions(t.Context())
	for _, s := range sessions {
		if s.State == driver.Running {
			t.Errorf("%s reported as running", s.ID)
		}
	}
}

// Running is the cheap list asked every few seconds: the live sessions'
// IDs, sorted, without the dead or the reused, and without reading a
// transcript, of which there are none here.
func TestRunningListsOnlyLiveSessionsSorted(t *testing.T) {
	f := newFixture(t)
	f.process(4242, "1000")
	f.process(4343, "2000")
	f.process(6666, "9999")
	f.write(".claude/sessions/4343.json", `{"pid":4343,"sessionId":"s-b","cwd":"/work/app","procStart":"2000"}`)
	f.write(".claude/sessions/4242.json", `{"pid":4242,"sessionId":"s-a","cwd":"/work/app","procStart":"1000"}`)
	f.write(".claude/sessions/5555.json", `{"pid":5555,"sessionId":"s-dead","cwd":"/work/app","procStart":"1000"}`)
	f.write(".claude/sessions/6666.json", `{"pid":6666,"sessionId":"s-reused","cwd":"/work/app","procStart":"1000"}`)

	ids, err := f.driver(true).Running(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"s-a", "s-b"}; !slices.Equal(ids, want) {
		t.Errorf("got %q, want %q", ids, want)
	}
}

func TestRunningIsEmptyWithNoSessions(t *testing.T) {
	f := newFixture(t)

	ids, err := f.driver(true).Running(t.Context())
	if err != nil || len(ids) != 0 {
		t.Errorf("got %q, %v; want none", ids, err)
	}
}

func TestATranscriptWithNoCwdIsSkipped(t *testing.T) {
	f := newFixture(t)
	f.write(".claude/projects/-x/s-nocwd.jsonl", `{"type":"ai-title","aiTitle":"x","sessionId":"s-nocwd"}`+"\n")

	sessions, _ := f.driver(true).Sessions(t.Context())
	if len(sessions) != 0 {
		t.Errorf("got %+v", sessions)
	}
}

func TestTrustIsReadFromClaudeJSONAndInherited(t *testing.T) {
	f := newFixture(t)
	f.write(".claude.json", `{"numStartups":3,"projects":{"/work":{"hasTrustDialogAccepted":true},"/other":{"hasTrustDialogAccepted":false}}}`)

	d := f.driver(true)

	for folder, want := range map[string]driver.Trust{
		"/work":         driver.Trusted,
		"/work/app":     driver.Trusted,
		"/other":        driver.NotTrusted,
		"/other/app":    driver.NotTrusted,
		"/elsewhere/me": driver.NotTrusted,
	} {
		if got := d.FolderTrust(folder); got != want {
			t.Errorf("%s: %s, want %s", folder, got, want)
		}
	}
}

func TestFlagsSayWhatRunsAtStart(t *testing.T) {
	f := newFixture(t)
	folder := filepath.Join(f.home, "repo")

	f.write("repo/.claude/settings.json", `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"make setup"}]}]}}`)
	f.write("repo/.mcp.json", `{"mcpServers":{"db":{"command":"db-mcp"},"web":{"command":"web-mcp"}}}`)

	flags := f.driver(true).FolderFlags(folder)

	var codes []string
	for _, fl := range flags {
		codes = append(codes, fl.Code)
	}

	if strings.Join(codes, ",") != "not_trusted,agent_config_runs_code" {
		t.Fatalf("codes = %v", codes)
	}

	msg := flags[1].Message
	if !strings.Contains(msg, "hooks") || !strings.Contains(msg, "2 MCP server") {
		t.Errorf("message = %q", msg)
	}
}

func TestSettingsWithoutHooksRaiseNoFlag(t *testing.T) {
	f := newFixture(t)
	f.write(".claude.json", fmt.Sprintf(`{"projects":{%q:{"hasTrustDialogAccepted":true}}}`, filepath.Join(f.home, "repo")))
	f.write("repo/.claude/settings.json", `{"permissions":{"allow":["Bash(make test)"]}}`)

	if flags := f.driver(true).FolderFlags(filepath.Join(f.home, "repo")); len(flags) != 0 {
		t.Errorf("flags = %+v", flags)
	}
}

func TestProcStartIsCountedAfterTheCommandName(t *testing.T) {
	stat := "4242 (claude (x)) S 1 1 1 0 -1 4194560 0 0 0 0 0 0 0 0 20 0 1 0 123456 0\n"
	if got := procStartOf(stat); got != "123456" {
		t.Errorf("got %q", got)
	}
}

func TestOnlyTheContractsStatusesAreReported(t *testing.T) {
	for in, want := range map[string]string{"idle": "idle", "busy": "busy", "waiting": "waiting", "shell": "busy", "compacting": "", "": ""} {
		if got := status(in); got != want {
			t.Errorf("status(%q) = %q, want %q", in, got, want)
		}
	}
}
