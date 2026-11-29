package gitinfo_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jroedel/agent-boot/foundation/gitinfo"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()

	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
		"GIT_COMMITTER_DATE=2026-11-27T10:00:00Z", "GIT_AUTHOR_DATE=2026-11-27T10:00:00Z")

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func repo(t *testing.T) string {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "trunk")

	return dir
}

func TestBranchAndLastCommit(t *testing.T) {
	dir := repo(t)
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "first")

	info := gitinfo.Of(t.Context(), dir)

	if info.Branch != "trunk" {
		t.Errorf("branch = %q", info.Branch)
	}

	if !info.LastCommitAt.Equal(time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("last commit = %v", info.LastCommitAt)
	}
}

func TestARepositoryWithNoCommitsIsZero(t *testing.T) {
	if info := gitinfo.Of(t.Context(), repo(t)); info != (gitinfo.Info{}) {
		t.Errorf("got %+v", info)
	}
}

func TestADetachedHeadHasNoBranch(t *testing.T) {
	dir := repo(t)
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "first")
	git(t, dir, "checkout", "-q", "--detach")

	if info := gitinfo.Of(t.Context(), dir); info.Branch != "" || info.LastCommitAt.IsZero() {
		t.Errorf("got %+v", info)
	}
}

func TestIgnored(t *testing.T) {
	dir := repo(t)
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".env\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := gitinfo.Ignored(t.Context(), dir, []string{".env", "id_rsa"})
	if !got[".env"] || got["id_rsa"] {
		t.Errorf("got %v", got)
	}
}
