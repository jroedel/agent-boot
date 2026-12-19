// Package inventorybus builds the inventory: everything agent-boot tells
// eumaeus about this machine, as one snapshot (docs/03-inventory.md).
//
// A snapshot is the folders worth starting an agent in, under the configured
// roots, and each driver's running and resumable sessions, with the facts
// the phone needs to choose among them. Nothing from a conversation is in it
// but session titles, which a machine can turn off.
package inventorybus

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jroedel/agent-boot/business/domain/companion"
	"github.com/jroedel/agent-boot/business/domain/driver"
	"github.com/jroedel/agent-boot/foundation/gitinfo"
)

// MaxBytes is the most eumaeus accepts for an inventory: 256 KiB, and 413
// above (docs/05, "What eumaeus decided"). A snapshot is trimmed to fit.
const MaxBytes = 256 << 10

// The contract's other limits (docs/openapi-workbench.yaml, Inventory): an
// inventory over them is refused whole, so a snapshot is trimmed to them
// as it is to MaxBytes.
const (
	MaxFolders  = 2000
	MaxSessions = 2000
	MaxFlags    = 16 // per folder

	// maxText and maxWord are the longest free text (a title, a branch, a
	// flag's message) and the longest word (a version) eumaeus accepts, in
	// bytes.
	maxText = 512
	maxWord = 128
)

// Config is what a scan needs.
type Config struct {
	Machine    Machine
	SendTitles bool     // reported, so the phone can say why titles are missing
	Roots      []string // absolute, or starting ~/
	MaxDepth   int
	Exclude    []string // globs, matched against a folder's name and its path
	Include    []string // folders that are always listed
	Home       string   // what ~/ means
	Drivers    []driver.Driver

	// Companions are the companions this machine enabled.
	Companions []companion.Companion
}

// Machine is the facts about this machine itself. They sit at the top level
// of the snapshot, where eumaeus's contract has them; the name is extra, and
// eumaeus ignores it, because the token already says which machine this is.
type Machine struct {
	Name             string `json:"machine_name"`
	OS               string `json:"os"`
	Arch             string `json:"arch"`
	AgentBootVersion string `json:"agent_boot_version"`
}

// Snapshot is one inventory. Its JSON is the body of eumaeus's PUT
// /machines/me/inventory (docs/openapi-workbench.yaml, Inventory), plus a few
// fields of agent-boot's own (omitted, generated_at, hash) that eumaeus
// ignores, as its contract promises for any field it doesn't know.
type Snapshot struct {
	Machine
	SendTitles  bool             `json:"send_titles"`
	Roots       []string         `json:"roots"`
	Drivers     []DriverInfo     `json:"drivers"`
	Companions  []CompanionInfo  `json:"companions,omitzero"`
	Folders     []Folder         `json:"folders"`
	Sessions    []driver.Session `json:"sessions"`
	Omitted     *Omitted         `json:"omitted,omitempty"`
	GeneratedAt time.Time        `json:"generated_at"`
	Hash        string           `json:"hash"`
}

// CompanionInfo is a companion's name and whether it can be had now: the
// phone can say "no browser: nobody is logged into the desktop" before
// anyone asks for one (docs/06, "workbench_list_machines").
type CompanionInfo struct {
	Name string `json:"name"`
	companion.Availability
}

// DriverInfo is a driver's name and what it can do, side by side in one
// object, as eumaeus's contract has them.
type DriverInfo struct {
	Name string `json:"name"`
	driver.Capabilities
}

// Omitted says what was left out to fit under MaxBytes.
type Omitted struct {
	Sessions int `json:"sessions"`
	Folders  int `json:"folders"`
}

// Folder is one place to start an agent (docs/03, "What is reported per
// folder").
type Folder struct {
	Path           string                  `json:"path"`
	Name           string                  `json:"name"`
	Root           string                  `json:"root"`
	Git            bool                    `json:"git"`
	Branch         string                  `json:"branch,omitempty"`
	LastCommitAt   time.Time               `json:"last_commit_at,omitzero"`
	LastSessionAt  time.Time               `json:"last_session_at,omitzero"`
	LastActivityAt time.Time               `json:"last_activity_at"`
	Running        int                     `json:"running"`
	Resumable      int                     `json:"resumable"`
	Trust          map[string]driver.Trust `json:"trust"`
	Flags          []driver.Flag           `json:"flags,omitzero"`
}

// Running are the sessions running now across every driver, as
// "<driver>/<id>", sorted. It is the cheap question asked with every request
// poll: when its answer differs from the one taken at the last scan, a
// session started or ended, and a scan is due (docs/03-inventory.md,
// "Searching"). The driver's name keeps two drivers' IDs apart.
func Running(ctx context.Context, cfg Config) ([]string, error) {
	var out []string

	for _, d := range cfg.Drivers {
		ids, err := d.Running(ctx)
		if err != nil {
			return nil, err
		}

		for _, id := range ids {
			out = append(out, d.Name()+"/"+id)
		}
	}

	slices.Sort(out)

	return out, nil
}

// Scan builds a snapshot.
func Scan(ctx context.Context, cfg Config, now time.Time) (Snapshot, error) {
	// Every list starts empty rather than nil, so that "none" is sent as
	// [] and never as null: eumaeus's contract requires the arrays, and
	// refuses an inventory without them.
	snap := Snapshot{
		Machine:     cfg.Machine,
		SendTitles:  cfg.SendTitles,
		Roots:       append([]string{}, cfg.Roots...),
		Drivers:     []DriverInfo{},
		Folders:     []Folder{},
		GeneratedAt: now,
	}

	sessions := []driver.Session{}

	for _, d := range cfg.Drivers {
		caps := d.Check(ctx)
		if caps.PermissionModes == nil {
			caps.PermissionModes = []string{} // required by the contract, even when empty
		}

		snap.Drivers = append(snap.Drivers, DriverInfo{Name: d.Name(), Capabilities: caps})

		s, err := d.Sessions(ctx)
		if err != nil {
			return Snapshot{}, err
		}

		sessions = append(sessions, s...)
	}

	for _, c := range cfg.Companions {
		snap.Companions = append(snap.Companions, CompanionInfo{Name: c.Name(), Availability: c.Check(ctx)})
	}

	found := walk(cfg)
	found = addHistoryFolders(cfg, found, sessions)

	for _, w := range found {
		f := Folder{Path: w.path, Name: w.name, Root: w.root, Git: w.git, Trust: map[string]driver.Trust{}}

		if w.git {
			info := gitinfo.Of(ctx, w.path)
			f.Branch, f.LastCommitAt = info.Branch, info.LastCommitAt
		}

		for _, d := range cfg.Drivers {
			f.Trust[d.Name()] = d.FolderTrust(w.path)
			f.Flags = append(f.Flags, d.FolderFlags(w.path)...)
		}

		f.Flags = append(f.Flags, secretsFlag(ctx, w.path, w.git)...)

		snap.Folders = append(snap.Folders, f)
	}

	countSessions(snap.Folders, sessions)

	// Eumaeus needs a time for every folder, to list them newest first. One
	// with no commit and no session (a fresh clone of an empty repository,
	// or an include that isn't a repository) gets the time its directory
	// last changed, which is the nearest thing to "last touched".
	for i := range snap.Folders {
		if f := &snap.Folders[i]; f.LastActivityAt.IsZero() {
			if info, err := os.Stat(f.Path); err == nil {
				f.LastActivityAt = info.ModTime()
			}
		}
	}

	snap.Sessions = sessions
	sortSnapshot(&snap)
	fit(&snap)

	snap.Hash = hashOf(snap)

	return snap, nil
}

// countSessions gives each folder its sessions: the ones that ran in it or
// in a folder inside it.
func countSessions(folders []Folder, sessions []driver.Session) {
	for i := range folders {
		f := &folders[i]

		for _, s := range sessions {
			if !within(s.Folder, f.Path) {
				continue
			}

			switch s.State {
			case driver.Running:
				f.Running++
			case driver.Resumable:
				f.Resumable++
			}

			if s.LastActivityAt.After(f.LastSessionAt) {
				f.LastSessionAt = s.LastActivityAt
			}
		}

		f.LastActivityAt = f.LastCommitAt
		if f.LastSessionAt.After(f.LastActivityAt) {
			f.LastActivityAt = f.LastSessionAt
		}
	}
}

// within reports whether path is dir or inside it.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// sortSnapshot puts the most recently touched first, which is the order the
// phone shows, and makes the hash independent of the order files were read.
func sortSnapshot(s *Snapshot) {
	slices.SortStableFunc(s.Folders, func(a, b Folder) int {
		return cmp.Or(b.LastActivityAt.Compare(a.LastActivityAt), cmp.Compare(a.Path, b.Path))
	})

	slices.SortStableFunc(s.Sessions, func(a, b driver.Session) int {
		return cmp.Or(b.LastActivityAt.Compare(a.LastActivityAt), cmp.Compare(a.ID, b.ID))
	})
}

// fit trims the snapshot under MaxBytes: the oldest resumable sessions go
// first, then the folders with no sessions, least recently active first.
// Running sessions and folders with sessions are never dropped.
//
// The size is measured once and each dropped element's own size subtracted,
// rather than encoding the whole snapshot again after every drop. A
// kilobyte is kept in hand for the "omitted" note and the commas.
func fit(s *Snapshot) {
	clipText(s)

	for i := range s.Folders {
		if f := &s.Folders[i]; len(f.Flags) > MaxFlags {
			// Warnings first, so that what is cut is the least of it.
			rank := func(x driver.Flag) int {
				if x.Severity == driver.Warn {
					return 0
				}

				return 1
			}

			slices.SortStableFunc(f.Flags, func(a, b driver.Flag) int { return cmp.Compare(rank(a), rank(b)) })
			f.Flags = f.Flags[:MaxFlags]
		}
	}

	for len(s.Sessions) > MaxSessions {
		if _, ok := dropOldest(&s.Sessions, func(x driver.Session) bool { return x.State == driver.Resumable }); !ok {
			break
		}

		omit(s).Sessions++
	}

	for len(s.Folders) > MaxFolders {
		if _, ok := dropOldest(&s.Folders, func(f Folder) bool { return f.Running == 0 && f.Resumable == 0 }); !ok {
			break
		}

		omit(s).Folders++
	}

	const margin = 1 << 10

	total := size(*s)

	for total > MaxBytes-margin {
		if n, ok := dropOldest(&s.Sessions, func(x driver.Session) bool { return x.State == driver.Resumable }); ok {
			total -= n
			omit(s).Sessions++

			continue
		}

		if n, ok := dropOldest(&s.Folders, func(f Folder) bool { return f.Running == 0 && f.Resumable == 0 }); ok {
			total -= n
			omit(s).Folders++

			continue
		}

		return
	}
}

// clipText shortens free text to what eumaeus accepts. One title over the
// limit would otherwise have the whole inventory refused.
func clipText(s *Snapshot) {
	for i := range s.Drivers {
		s.Drivers[i].Version = clip(s.Drivers[i].Version, maxWord)
	}

	for i := range s.Companions {
		s.Companions[i].Reason = clip(s.Companions[i].Reason, maxText)
	}

	for i := range s.Folders {
		f := &s.Folders[i]
		f.Name, f.Branch = clip(f.Name, maxText), clip(f.Branch, maxText)

		for j := range f.Flags {
			f.Flags[j].Message = clip(f.Flags[j].Message, maxText)
		}
	}

	for i := range s.Sessions {
		x := &s.Sessions[i]
		x.Title, x.Branch = clip(x.Title, maxText), clip(x.Branch, maxText)
	}
}

// clip shortens s to at most n bytes, on a character boundary, marking the
// cut with an ellipsis.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}

	const more = "…"

	s = s[:n-len(more)]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}

	return s + more
}

func omit(s *Snapshot) *Omitted {
	if s.Omitted == nil {
		s.Omitted = &Omitted{}
	}

	return s.Omitted
}

// dropOldest removes the last element (the oldest, after sorting) for which
// ok is true, and reports how many bytes of JSON it took with it.
func dropOldest[T any](xs *[]T, ok func(T) bool) (int, bool) {
	for i := len(*xs) - 1; i >= 0; i-- {
		if ok((*xs)[i]) {
			b, _ := json.Marshal((*xs)[i])
			*xs = slices.Delete(*xs, i, i+1)

			return len(b) + 1, true
		}
	}

	return 0, false
}

func size(s Snapshot) int {
	b, _ := json.Marshal(s)
	return len(b)
}

// hashOf is the snapshot's hash without its time and hash, so that two scans
// of an unchanged machine hash the same, and the snapshot is sent only when
// something changed (docs/03, "Sending it").
func hashOf(s Snapshot) string {
	s.GeneratedAt, s.Hash = time.Time{}, ""

	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:])
}
