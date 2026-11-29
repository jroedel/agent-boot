package runner

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

// Record is one session this agent-boot started, kept in started.json in the
// state directory (docs/02, "Where files live"). It is how stop knows which
// sessions it may stop: only these (docs/07).
type Record struct {
	ID        string    `json:"id"`   // the short ID naming the scope
	Unit      string    `json:"unit"` // the scope, <prefix>-session-<id>.scope
	Driver    string    `json:"driver"`
	SessionID string    `json:"session_id"`
	Folder    string    `json:"folder"`
	Name      string    `json:"name"`
	Window    string    `json:"window"` // tmux's window ID
	PID       int       `json:"pid"`
	URL       string    `json:"url,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// records is the started-sessions file. Reads need no lock, because the
// file is only ever replaced whole, by a rename; a change takes an flock on
// a file beside it, so the daemon and a person at the command line can't
// lose each other's changes.
type records struct {
	path string
}

func (r records) load() ([]Record, error) {
	b, err := os.ReadFile(r.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var out []Record
	if err := json.Unmarshal(b, &out); err != nil {
		// A file nobody can read only costs the ability to stop older
		// sessions from the phone (docs/02); say so rather than stop working.
		return nil, errors.New(r.path + " can't be read, so sessions started before now can't be stopped from here: " + err.Error())
	}

	return out, nil
}

// change applies fn to the records under the lock and writes the result.
func (r records) change(fn func([]Record) []Record) error {
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		return err
	}

	lock, err := os.OpenFile(r.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()

	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}

	list, err := r.load()
	if err != nil {
		list = nil
	}

	b, err := json.MarshalIndent(fn(list), "", "  ")
	if err != nil {
		return err
	}

	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}

	return os.Rename(tmp, r.path)
}

// add records a session, replacing any older record of the same agent
// session: a resumed session is the same conversation in a new process.
func (r records) add(rec Record) error {
	return r.change(func(list []Record) []Record {
		list = slices.DeleteFunc(list, func(x Record) bool {
			return x.ID == rec.ID || (x.Driver == rec.Driver && x.SessionID == rec.SessionID)
		})

		return append(list, rec)
	})
}

func (r records) remove(id string) error {
	return r.change(func(list []Record) []Record {
		return slices.DeleteFunc(list, func(x Record) bool { return x.ID == id })
	})
}
