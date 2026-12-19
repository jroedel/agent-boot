package inventorybus

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jroedel/agent-boot/business/domain/driver"
)

// fakeDriver reports what a test tells it to.
type fakeDriver struct {
	name     string // "fake" when empty
	sessions []driver.Session
	trusted  []string
}

func (f fakeDriver) Name() string { return cmp.Or(f.name, "fake") }
func (f fakeDriver) Check(context.Context) driver.Capabilities {
	return driver.Capabilities{Installed: true, Version: "1.0"}
}
func (f fakeDriver) Sessions(context.Context) ([]driver.Session, error) { return f.sessions, nil }
func (f fakeDriver) Running(context.Context) ([]string, error) {
	var ids []string

	for _, s := range f.sessions {
		if s.State == driver.Running {
			ids = append(ids, s.ID)
		}
	}

	slices.Sort(ids)

	return ids, nil
}
func (f fakeDriver) FolderTrust(folder string) driver.Trust {
	if slices.Contains(f.trusted, folder) {
		return driver.Trusted
	}

	return driver.NotTrusted
}
func (f fakeDriver) FolderFlags(string) []driver.Flag { return nil }

// The inventory never launches anything.
func (f fakeDriver) LaunchCommand(driver.LaunchSpec) (driver.Command, error) {
	return driver.Command{}, nil
}
func (f fakeDriver) ResumeCommand(driver.ResumeSpec) (driver.Command, error) {
	return driver.Command{}, nil
}
func (f fakeDriver) Ready(int) (driver.Started, error)              { return driver.Started{}, nil }
func (f fakeDriver) Companions() []string                           { return nil }
func (f fakeDriver) TrustPrompt(string) (shown bool, keys []string) { return false, nil }

var now = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

// tree makes directories under a temp root; a name ending in /.git makes a
// repository.
func tree(t *testing.T, dirs ...string) string {
	t.Helper()

	root := t.TempDir()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func names(fs []Folder) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Name)
	}

	slices.Sort(out)

	return out
}

func scan(t *testing.T, cfg Config) Snapshot {
	t.Helper()

	if cfg.Drivers == nil {
		cfg.Drivers = []driver.Driver{fakeDriver{}}
	}

	s, err := Scan(t.Context(), cfg, now)
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func TestRunningNamesTheDriverAndSortsAcrossDrivers(t *testing.T) {
	cfg := Config{Drivers: []driver.Driver{
		fakeDriver{name: "zeta", sessions: []driver.Session{{ID: "a", State: driver.Running}}},
		fakeDriver{name: "alpha", sessions: []driver.Session{
			{ID: "b", State: driver.Running},
			{ID: "old", State: driver.Resumable},
			{ID: "a", State: driver.Running},
		}},
	}}

	got, err := Running(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"alpha/a", "alpha/b", "zeta/a"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestTheWalkFindsRepositoriesAndStopsInsideThem(t *testing.T) {
	root := tree(t,
		"app/.git",
		"app/vendor/lib/.git",   // inside a repository: not a project of its own
		"clients/acme/.git",     // two levels down
		"deep/a/b/c/.git",       // below max_depth
		".hidden/x/.git",        // hidden
		"node_modules/pkg/.git", // never searched
		"scratch/notes",         // no repository, no history
		"skipme/.git",           // excluded
	)

	s := scan(t, Config{Roots: []string{root}, MaxDepth: 3, Exclude: []string{"skip*"}})

	if got := strings.Join(names(s.Folders), ","); got != "app,clients/acme" {
		t.Errorf("folders = %s", got)
	}
}

func TestAWorktreeIsARepository(t *testing.T) {
	root := tree(t, "wt")
	if err := os.WriteFile(filepath.Join(root, "wt", ".git"), []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := names(scan(t, Config{Roots: []string{root}, MaxDepth: 3}).Folders); len(got) != 1 || got[0] != "wt" {
		t.Errorf("folders = %v", got)
	}
}

func TestIncludeListsAFolderWithoutARepository(t *testing.T) {
	root := tree(t, "plain")
	s := scan(t, Config{Roots: []string{root}, MaxDepth: 3, Include: []string{filepath.Join(root, "plain")}})

	if got := names(s.Folders); len(got) != 1 || got[0] != "plain" || s.Folders[0].Git {
		t.Errorf("folders = %+v", s.Folders)
	}
}

func TestAFolderWithHistoryIsListedUnderARootOnly(t *testing.T) {
	root := tree(t, "notes/2026", "repo/.git")
	outside := t.TempDir()

	d := fakeDriver{sessions: []driver.Session{
		{ID: "a", Folder: filepath.Join(root, "notes/2026"), State: driver.Resumable, LastActivityAt: now},
		{ID: "b", Folder: outside, State: driver.Resumable, LastActivityAt: now},
		{ID: "c", Folder: filepath.Join(root, "repo/sub"), State: driver.Running, LastActivityAt: now},
	}}

	s := scan(t, Config{Roots: []string{root}, MaxDepth: 3, Drivers: []driver.Driver{d}})

	if got := strings.Join(names(s.Folders), ","); got != "notes/2026,repo" {
		t.Errorf("folders = %s", got)
	}

	for _, f := range s.Folders {
		if f.Name == "repo" && (f.Running != 1 || f.Resumable != 0) {
			t.Errorf("a session in a subfolder wasn't counted for its repository: %+v", f)
		}
	}
}

func TestFoldersAreMostRecentlyActiveFirst(t *testing.T) {
	root := tree(t, "old/.git", "busy/.git", "quiet/.git")

	d := fakeDriver{sessions: []driver.Session{
		{ID: "x", Folder: filepath.Join(root, "busy"), State: driver.Resumable, LastActivityAt: now.Add(-time.Hour)},
		{ID: "y", Folder: filepath.Join(root, "old"), State: driver.Resumable, LastActivityAt: now.Add(-48 * time.Hour)},
	}}

	// quiet has no commit and no session, so its directory's own time
	// stands in, which eumaeus needs for every folder.
	quietAt := now.Add(-72 * time.Hour)
	if err := os.Chtimes(filepath.Join(root, "quiet"), quietAt, quietAt); err != nil {
		t.Fatal(err)
	}

	s := scan(t, Config{Roots: []string{root}, MaxDepth: 2, Drivers: []driver.Driver{d}})

	var order []string
	for _, f := range s.Folders {
		order = append(order, f.Name)
	}

	if strings.Join(order, ",") != "busy,old,quiet" {
		t.Errorf("order = %v", order)
	}

	if !s.Folders[0].LastActivityAt.Equal(now.Add(-time.Hour)) {
		t.Errorf("last activity = %v", s.Folders[0].LastActivityAt)
	}

	if !s.Folders[2].LastActivityAt.Equal(quietAt) {
		t.Errorf("quiet's last activity = %v", s.Folders[2].LastActivityAt)
	}
}

func TestTrustIsAskedOfEveryDriver(t *testing.T) {
	root := tree(t, "a/.git", "b/.git")
	d := fakeDriver{trusted: []string{filepath.Join(root, "a")}}

	s := scan(t, Config{Roots: []string{root}, MaxDepth: 2, Drivers: []driver.Driver{d}})

	for _, f := range s.Folders {
		want := driver.NotTrusted
		if f.Name == "a" {
			want = driver.Trusted
		}

		if f.Trust["fake"] != want {
			t.Errorf("%s: trust %v", f.Name, f.Trust)
		}
	}
}

func TestSecretsAreFlaggedByNameOnly(t *testing.T) {
	root := tree(t, "app/.git", "app/deploy")
	for _, name := range []string{"app/.env", "app/.env.example", "app/deploy/server.pem", "app/id_ed25519.pub"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("SECRET=do-not-read"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := scan(t, Config{Roots: []string{root}, MaxDepth: 2})

	var msg string
	for _, f := range s.Folders[0].Flags {
		if f.Code == "secrets_present" {
			msg = f.Message
		}
	}

	if !strings.Contains(msg, "2 files") || !strings.Contains(msg, ".env,") || !strings.Contains(msg, "deploy/server.pem") {
		t.Errorf("message = %q", msg)
	}

	if strings.Contains(msg, "example") || strings.Contains(msg, ".pub") || strings.Contains(msg, "do-not-read") {
		t.Errorf("message names the wrong things: %q", msg)
	}
}

func TestTheHashIgnoresTheTime(t *testing.T) {
	root := tree(t, "app/.git")
	cfg := Config{Roots: []string{root}, MaxDepth: 2, Drivers: []driver.Driver{fakeDriver{}}}

	a, _ := Scan(t.Context(), cfg, now)
	b, _ := Scan(t.Context(), cfg, now.Add(time.Hour))

	if a.Hash == "" || a.Hash != b.Hash {
		t.Errorf("hashes %s and %s differ for the same machine", a.Hash, b.Hash)
	}
}

func TestAnOversizedSnapshotDropsOldResumableSessionsFirst(t *testing.T) {
	root := tree(t, "app/.git")
	long := strings.Repeat("x", 900)

	var sessions []driver.Session
	for i := range 400 {
		sessions = append(sessions, driver.Session{
			ID: fmt.Sprintf("r%03d", i), Folder: filepath.Join(root, "app"), Title: long,
			State: driver.Resumable, LastActivityAt: now.Add(-time.Duration(i) * time.Minute),
		})
	}

	sessions = append(sessions, driver.Session{ID: "live", Folder: filepath.Join(root, "app"), State: driver.Running, LastActivityAt: now.Add(-1000 * time.Hour)})

	s := scan(t, Config{Roots: []string{root}, MaxDepth: 2, Drivers: []driver.Driver{fakeDriver{sessions: sessions}}})

	if n := size(s); n > MaxBytes {
		t.Fatalf("snapshot is %d bytes", n)
	}

	if s.Omitted == nil || s.Omitted.Sessions == 0 {
		t.Fatal("nothing recorded as omitted")
	}

	ids := map[string]bool{}
	for _, x := range s.Sessions {
		ids[x.ID] = true
	}

	if !ids["live"] {
		t.Error("a running session was dropped")
	}

	if !ids["r000"] || ids["r399"] {
		t.Error("the newest resumable session should stay and the oldest go")
	}
}

// TestNothingIsSentAsNull: eumaeus's contract requires the lists, and an
// empty one has to arrive as [], or the whole inventory is refused.
func TestNothingIsSentAsNull(t *testing.T) {
	s := scan(t, Config{Roots: []string{t.TempDir()}})

	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{`"sessions":[]`, `"folders":[]`, `"permission_modes":[]`, `"agent_boot_version":`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %s in %s", want, b)
		}
	}
}

func TestTheContractsCountsAreKept(t *testing.T) {
	root := tree(t, "app/.git")

	var sessions []driver.Session
	for i := range MaxSessions + 5 {
		sessions = append(sessions, driver.Session{ID: fmt.Sprintf("s%d", i), Folder: filepath.Join(root, "app"), State: driver.Resumable, LastActivityAt: now.Add(-time.Duration(i) * time.Minute)})
	}

	s := scan(t, Config{Roots: []string{root}, MaxDepth: 2, Drivers: []driver.Driver{fakeDriver{sessions: sessions}}})

	if len(s.Sessions) > MaxSessions || s.Omitted == nil || s.Omitted.Sessions < 5 {
		t.Errorf("%d sessions, omitted %+v", len(s.Sessions), s.Omitted)
	}

	if s.Sessions[0].ID != "s0" {
		t.Errorf("the newest session was dropped: %s", s.Sessions[0].ID)
	}

	f := Folder{}
	for i := range MaxFlags + 3 {
		f.Flags = append(f.Flags, driver.Flag{Code: fmt.Sprint(i), Severity: driver.Info})
	}

	f.Flags = append(f.Flags, driver.Flag{Code: "last", Severity: driver.Warn})
	snap := Snapshot{Folders: []Folder{f}}
	fit(&snap)

	if got := snap.Folders[0].Flags; len(got) != MaxFlags || got[0].Code != "last" {
		t.Errorf("flags = %v", got)
	}
}

func TestLongTextIsCutToWhatEumaeusTakes(t *testing.T) {
	snap := Snapshot{
		Sessions: []driver.Session{{ID: "s", Title: strings.Repeat("é", 400)}},
		Folders:  []Folder{{Flags: []driver.Flag{{Message: strings.Repeat("x", 600)}}}},
	}
	fit(&snap)

	if title := snap.Sessions[0].Title; len(title) > maxText || !utf8.ValidString(title) || !strings.HasSuffix(title, "…") {
		t.Errorf("title is %d bytes", len(title))
	}

	if msg := snap.Folders[0].Flags[0].Message; len(msg) > maxText {
		t.Errorf("message is %d bytes", len(msg))
	}
}
