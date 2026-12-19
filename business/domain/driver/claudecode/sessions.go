package claudecode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jroedel/agent-boot/business/domain/driver"
)

// liveSession is ~/.claude/sessions/<pid>.json, which a running Claude Code
// session keeps up to date. Only the fields read here are declared.
type liveSession struct {
	PID             int    `json:"pid"`
	SessionID       string `json:"sessionId"`
	Cwd             string `json:"cwd"`
	StartedAt       int64  `json:"startedAt"` // Unix ms
	UpdatedAt       int64  `json:"updatedAt"` // Unix ms
	Status          string `json:"status"`    // idle, busy, waiting, shell (see status)
	BridgeSessionID string `json:"bridgeSessionId"`
	ProcStart       string `json:"procStart"` // field 22 of /proc/<pid>/stat
}

// Sessions are the running sessions, from ~/.claude/sessions, and the
// resumable ones, from the transcripts in ~/.claude/projects.
func (d *Driver) Sessions(ctx context.Context) ([]driver.Session, error) {
	running := d.running()

	transcripts, err := filepath.Glob(filepath.Join(d.claudeDir(), "projects", "*", "*.jsonl"))
	if err != nil {
		return nil, err
	}

	cutoff := d.cfg.Now().Add(-d.cfg.ResumableMaxAge)
	sessions := make([]driver.Session, 0, len(running)+len(transcripts))

	for _, path := range transcripts {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		id := strings.TrimSuffix(filepath.Base(path), ".jsonl")

		info, err := os.Stat(path)
		if err != nil {
			continue
		}

		if s, ok := running[id]; ok {
			// Running: the transcript adds the title and branch the live
			// file doesn't carry.
			meta := readTranscript(path)
			s.Title, s.Branch = d.title(meta), meta.branch
			running[id] = s

			continue
		}

		// The file's time, not the last line's: lines are not reliably in
		// time order, and the file is written last at the last activity.
		if d.cfg.ResumableMaxAge > 0 && info.ModTime().Before(cutoff) {
			continue
		}

		meta := readTranscript(path)
		if meta.cwd == "" {
			// A transcript that never recorded where it ran can't be
			// resumed anywhere sensible.
			continue
		}

		sessions = append(sessions, driver.Session{
			Driver:             Name,
			ID:                 id,
			Folder:             meta.cwd,
			Title:              d.title(meta),
			Branch:             meta.branch,
			State:              driver.Resumable,
			StartedByAgentBoot: d.startedByAgentBoot(id),
			StartedAt:          meta.firstAt,
			LastActivityAt:     info.ModTime(),
		})
	}

	for _, s := range running {
		sessions = append(sessions, s)
	}

	return sessions, nil
}

func (d *Driver) title(m transcriptMeta) string {
	if !d.cfg.SendTitles {
		return ""
	}

	return m.title
}

func (d *Driver) startedByAgentBoot(id string) bool {
	return d.cfg.StartedByAgentBoot != nil && d.cfg.StartedByAgentBoot(id)
}

// Running are the IDs of the running sessions: the session files and their
// processes, and no transcript, so that it can be asked every few seconds.
func (d *Driver) Running(context.Context) ([]string, error) {
	live := d.live()

	ids := make([]string, 0, len(live))
	for _, ls := range live {
		ids = append(ids, ls.SessionID)
	}

	slices.Sort(ids)

	return slices.Compact(ids), nil
}

// live reads ~/.claude/sessions/*.json, keeping only the ones whose process
// is alive and is the process that wrote the file: a PID reused after a
// crash or a reboot would otherwise report a session that is long gone.
func (d *Driver) live() []liveSession {
	files, _ := filepath.Glob(filepath.Join(d.claudeDir(), "sessions", "*.json"))
	out := make([]liveSession, 0, len(files))

	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}

		var ls liveSession
		if json.Unmarshal(b, &ls) != nil || ls.SessionID == "" || ls.PID <= 0 {
			continue
		}

		if !d.alive(ls.PID, ls.ProcStart) {
			continue
		}

		out = append(out, ls)
	}

	return out
}

// running are the running sessions, by ID, as the inventory reports them.
func (d *Driver) running() map[string]driver.Session {
	live := d.live()
	out := make(map[string]driver.Session, len(live))

	for _, ls := range live {
		out[ls.SessionID] = driver.Session{
			Driver:             Name,
			ID:                 ls.SessionID,
			Folder:             ls.Cwd,
			State:              driver.Running,
			Status:             status(ls.Status),
			RemoteControl:      ls.BridgeSessionID != "",
			StartedByAgentBoot: d.startedByAgentBoot(ls.SessionID),
			StartedAt:          fromMillis(ls.StartedAt),
			LastActivityAt:     fromMillis(ls.UpdatedAt),
		}
	}

	return out
}

// status is a running session's status as the inventory reports it: idle,
// busy or waiting, the three eumaeus's contract allows. Claude Code 2.1.332
// also writes "shell" while a session runs a command, which to a person on
// a phone is busy. Anything else, from a later Claude Code, is left out
// rather than sent, because eumaeus refuses the whole inventory over one
// status it doesn't know.
func status(s string) string {
	switch s {
	case "idle", "busy", "waiting":
		return s
	case "shell":
		return "busy"
	default:
		return ""
	}
}

// alive reports whether pid is running and started when the session file
// says it did.
func (d *Driver) alive(pid int, procStart string) bool {
	b, err := os.ReadFile(filepath.Join(d.cfg.Proc, strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}

	if procStart == "" {
		return true
	}

	return procStartOf(string(b)) == procStart
}

// procStartOf is field 22 of /proc/<pid>/stat, the process's start time in
// clock ticks since boot. The fields are counted after the command name's
// closing parenthesis, because the name itself may hold spaces or parens.
func procStartOf(stat string) string {
	_, after, ok := strings.CutLast(stat, ")")
	if !ok {
		return ""
	}

	fields := strings.Fields(after)

	// After ")" the first field is field 3 (state); field 22 is index 19.
	if len(fields) < 20 {
		return ""
	}

	return fields[19]
}

func fromMillis(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}

	return time.UnixMilli(ms)
}

// transcriptMeta is what is read from a transcript: where it ran, its
// branch, its title, and when it began. Never what was said.
type transcriptMeta struct {
	cwd     string
	branch  string
	title   string
	firstAt time.Time
}

// headBytes and tailBytes bound how much of a transcript is read. The cwd is
// near the start; the newest title is near the end, because Claude Code
// appends title lines again over a session's life.
const (
	headBytes = 256 << 10
	tailBytes = 64 << 10
)

// transcriptLine is the fields read from one line of a transcript.
type transcriptLine struct {
	Type        string `json:"type"`
	Cwd         string `json:"cwd"`
	GitBranch   string `json:"gitBranch"`
	Timestamp   string `json:"timestamp"`
	CustomTitle string `json:"customTitle"`
	AITitle     string `json:"aiTitle"`
}

func readTranscript(path string) transcriptMeta {
	var m transcriptMeta

	f, err := os.Open(path)
	if err != nil {
		return m
	}
	defer f.Close()

	// The head: the first line that says where the session ran.
	sc := bufio.NewScanner(io.LimitReader(f, headBytes))
	sc.Buffer(make([]byte, 0, 64<<10), headBytes)

	for sc.Scan() {
		var l transcriptLine
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}

		if m.firstAt.IsZero() && l.Timestamp != "" {
			m.firstAt, _ = time.Parse(time.RFC3339Nano, l.Timestamp)
		}

		if l.Cwd != "" {
			m.cwd, m.branch = l.Cwd, l.GitBranch
			break
		}
	}

	// A line longer than the scanner's buffer (a pasted image, say) ends the
	// head early. That is not an error here: the tail below records the cwd
	// too, on every message line.
	_ = sc.Err()

	// The tail: the newest title and branch.
	info, err := f.Stat()
	if err != nil {
		return m
	}

	start := max(info.Size()-tailBytes, 0)

	tail := make([]byte, info.Size()-start)
	if _, err := f.ReadAt(tail, start); err != nil && err != io.EOF {
		return m
	}

	if start > 0 {
		// The first line is probably cut; drop it.
		if i := bytes.IndexByte(tail, '\n'); i >= 0 {
			tail = tail[i+1:]
		}
	}

	var custom, ai string

	for line := range bytes.SplitSeq(tail, []byte("\n")) {
		var l transcriptLine
		if len(line) == 0 || json.Unmarshal(line, &l) != nil {
			continue
		}

		switch {
		case l.Type == "custom-title" && l.CustomTitle != "":
			custom = l.CustomTitle
		case l.Type == "ai-title" && l.AITitle != "":
			ai = l.AITitle
		case l.GitBranch != "":
			m.branch = l.GitBranch
		}

		if m.cwd == "" && l.Cwd != "" {
			m.cwd = l.Cwd
		}
	}

	// A title a person gave beats one the model made up.
	m.title = custom
	if m.title == "" {
		m.title = ai
	}

	return m
}
