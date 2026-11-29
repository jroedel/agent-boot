// Package gitinfo answers two questions about a git repository: which branch
// it is on, and when its last commit was made (docs/03-inventory.md, "What is
// reported per folder").
//
// One `git log` per repository answers both. Not whether the working tree is
// dirty: that costs a `git status` on every repository on every scan, and the
// agent can answer it once it is running.
//
// This is a foundation leaf: it knows repositories, not agents.
package gitinfo

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// Info is what is known about a repository. Both fields are zero for a
// repository with no commits yet, or when git isn't installed.
type Info struct {
	Branch       string    // "" when HEAD is detached
	LastCommitAt time.Time // the committer date of HEAD
}

// Of reads the repository at dir.
func Of(ctx context.Context, dir string) Info {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// %cI is the committer date, strict ISO 8601; %D is the refs pointing at
	// HEAD, "HEAD -> main, origin/main" on a branch and "HEAD" when detached.
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "log", "-1", "--format=%cI%x00%D").Output()
	if err != nil {
		return Info{}
	}

	date, refs, _ := strings.Cut(strings.TrimSpace(string(out)), "\x00")

	var info Info

	info.LastCommitAt, _ = time.Parse(time.RFC3339, date)

	for ref := range strings.SplitSeq(refs, ", ") {
		if branch, ok := strings.CutPrefix(ref, "HEAD -> "); ok {
			info.Branch = branch
		}
	}

	return info
}

// Ignored reports which of paths, relative to the repository at dir, git
// ignores. A folder that isn't a repository ignores nothing.
func Ignored(ctx context.Context, dir string, paths []string) map[string]bool {
	ignored := make(map[string]bool, len(paths))
	if len(paths) == 0 {
		return ignored
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "check-ignore", "--"}, paths...)...)

	// check-ignore exits 1 when nothing is ignored, which is an answer, not
	// a failure; its output is the ignored paths either way.
	out, _ := cmd.Output()

	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if line != "" {
			ignored[line] = true
		}
	}

	return ignored
}
