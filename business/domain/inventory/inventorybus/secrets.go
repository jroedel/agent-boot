package inventorybus

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jroedel/agent-boot/business/domain/driver"
	"github.com/jroedel/agent-boot/foundation/gitinfo"
)

// secretPatterns are the file names that commonly hold secrets
// (docs/03, "Safety checks").
var secretPatterns = []string{".env", ".env.*", "secrets.env", "*.pem", "*.key", "id_rsa", "id_rsa.*", "id_ed25519", "id_ed25519.*"}

// notSecrets are names the patterns catch that are examples or public halves.
var notSecrets = []string{".env.example", ".env.sample", ".env.template", "secrets.env.example"}

// secretsFlag is the folder check that knows nothing about agents: files
// that usually hold secrets, in the folder's top two levels, that git does
// not ignore. The agent will be able to read them. Only names are reported,
// never contents.
func secretsFlag(ctx context.Context, folder string, git bool) []driver.Flag {
	var candidates []string

	for _, pattern := range secretPatterns {
		for _, glob := range []string{pattern, filepath.Join("*", pattern)} {
			matches, _ := filepath.Glob(filepath.Join(folder, glob))

			for _, m := range matches {
				rel, _ := filepath.Rel(folder, m)
				if strings.HasSuffix(m, ".pub") || slices.Contains(notSecrets, filepath.Base(m)) || inHidden(rel) {
					continue
				}

				if info, err := os.Stat(m); err == nil && info.Mode().IsRegular() && !slices.Contains(candidates, rel) {
					candidates = append(candidates, rel)
				}
			}
		}
	}

	if git {
		ignored := gitinfo.Ignored(ctx, folder, candidates)
		candidates = slices.DeleteFunc(candidates, func(c string) bool { return ignored[c] })
	}

	if len(candidates) == 0 {
		return nil
	}

	slices.Sort(candidates)

	return []driver.Flag{{
		Code: "secrets_present", Source: "folder", Severity: driver.Warn,
		Message: fmt.Sprintf("%d %s that usually hold secrets, which an agent here can read: %s",
			len(candidates), plural(len(candidates), "file", "files"), strings.Join(candidates, ", ")),
	}}
}

// inHidden reports whether a relative path passes through a hidden folder
// (".git", ".venv"), which the walk never searches either.
func inHidden(rel string) bool {
	dir := filepath.Dir(rel)
	return dir != "." && strings.HasPrefix(dir, ".")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}

	return many
}
