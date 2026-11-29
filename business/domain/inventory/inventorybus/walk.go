package inventorybus

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jroedel/agent-boot/business/domain/driver"
)

// found is a folder the walk found, before anything is asked about it.
type found struct {
	path, name, root string
	git              bool
}

// skipped are directory names never searched (docs/03, "Searching"), on top
// of hidden ones and the configured excludes.
var skipped = []string{"node_modules", "vendor"}

// walk finds the folders under the roots: git repositories (a .git directory
// or file), not descending into one once found, at most MaxDepth levels below
// a root, never following a symlink, plus the configured includes.
func walk(cfg Config) []found {
	var out []found

	seen := map[string]bool{}

	add := func(f found) {
		if !seen[f.path] {
			seen[f.path] = true
			out = append(out, f)
		}
	}

	for _, r := range cfg.Roots {
		root := expand(r, cfg.Home)

		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				// A folder that can't be read is skipped, not fatal: one
				// unreadable directory mustn't hide every other project.
				return nil
			}

			if path != root && excluded(path, cfg.Exclude, cfg.Home) {
				return fs.SkipDir
			}

			if isRepo(path) {
				add(found{path: path, name: nameUnder(path, root), root: r, git: true})
				return fs.SkipDir
			}

			if depth(root, path) >= cfg.MaxDepth && cfg.MaxDepth > 0 {
				return fs.SkipDir
			}

			return nil
		})
	}

	for _, inc := range cfg.Include {
		path := expand(inc, cfg.Home)

		if info, err := os.Stat(path); err == nil && info.IsDir() {
			root, rel := rootOf(path, cfg)
			add(found{path: path, name: rel, root: root, git: isRepo(path)})
		}
	}

	return out
}

// addHistoryFolders adds the folders that have Claude Code history but no
// repository, under a root (docs/03, "What counts as a folder"): someone
// has already worked there with an agent.
func addHistoryFolders(cfg Config, folders []found, sessions []driver.Session) []found {
	for _, s := range sessions {
		if s.Folder == "" || slices.ContainsFunc(folders, func(f found) bool { return within(s.Folder, f.path) }) {
			continue
		}

		root, rel := rootOf(s.Folder, cfg)
		if root == "" {
			continue
		}

		if info, err := os.Stat(s.Folder); err != nil || !info.IsDir() {
			continue
		}

		folders = append(folders, found{path: s.Folder, name: rel, root: root})
	}

	return folders
}

func isRepo(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// excluded reports whether a directory is hidden, always skipped, or matches
// a configured exclude by its name or its whole path.
func excluded(path string, patterns []string, home string) bool {
	base := filepath.Base(path)

	if strings.HasPrefix(base, ".") || slices.Contains(skipped, base) {
		return true
	}

	for _, p := range patterns {
		p = expand(p, home)

		if ok, _ := filepath.Match(p, base); ok {
			return true
		}

		if ok, _ := filepath.Match(p, path); ok {
			return true
		}
	}

	return false
}

func depth(root, path string) int {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." {
		return 0
	}

	return strings.Count(rel, string(filepath.Separator)) + 1
}

// nameUnder is what a person says on the phone: the path below its root, or
// the root's own name for a root that is itself a repository.
func nameUnder(path, root string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." {
		return filepath.Base(path)
	}

	return rel
}

// rootOf finds the configured root a path is under, as configured, and the
// path's name below it; "" when it is under none.
func rootOf(path string, cfg Config) (string, string) {
	for _, r := range cfg.Roots {
		if root := expand(r, cfg.Home); within(path, root) {
			return r, nameUnder(path, root)
		}
	}

	return "", filepath.Base(path)
}

// expand turns a leading ~/ into the home directory.
func expand(p, home string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(home, rest)
	}

	return filepath.Clean(p)
}
