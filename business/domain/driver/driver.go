// Package driver holds what every driver shares: the shape of a session, a
// folder's trust, a safety flag, and what a driver can do
// (docs/04-drivers.md, "The interface").
//
// A driver is everything agent-boot knows about one kind of coding agent;
// the rest of the program knows only these types. A driver says what to run
// and how to tell that it came up; the runner, in package runner, decides
// how it runs, the same way for every driver.
package driver

import (
	"context"
	"fmt"
	"time"
)

// Driver is one kind of coding agent.
type Driver interface {
	// Name is the driver's name, as requests and the inventory say it.
	Name() string

	// Check reports what the agent can do on this machine right now.
	Check(ctx context.Context) Capabilities

	// Sessions are the agent's running and resumable sessions
	// (docs/03-inventory.md, "Sessions").
	Sessions(ctx context.Context) ([]Session, error)

	// Running are the IDs of the sessions running now, sorted. It is asked
	// with every request poll, every few seconds, so that a session started
	// or closed at the desk reaches the phone at once (docs/03-inventory.md,
	// "Searching"), and so it must be cheap: Sessions reads every transcript
	// in the window, which is fine every few minutes and not every few
	// seconds.
	Running(ctx context.Context) ([]string, error)

	// FolderTrust is whether the agent will start in folder without asking
	// (docs/04, "Folder trust").
	FolderTrust(folder string) Trust

	// FolderFlags are this agent's safety checks on folder
	// (docs/03, "Safety checks").
	FolderFlags(folder string) []Flag

	// LaunchCommand is the command that starts a new session, built from
	// fixed parts and the spec's validated values.
	LaunchCommand(spec LaunchSpec) (Command, error)

	// ResumeCommand is the command that continues a session.
	ResumeCommand(spec ResumeSpec) (Command, error)

	// Ready reports whether the agent running as process pid has come up and
	// can be reached. While it hasn't, the error is a NotReady saying why,
	// and the runner asks again until its deadline; any other error ends the
	// wait at once.
	Ready(pid int) (Started, error)

	// Companions are the companions this agent can use (docs/04,
	// "Companions"), such as "browser".
	Companions() []string

	// TrustPrompt reports whether screen shows the agent asking whether to
	// trust its folder, and the keys that answer yes from where its cursor
	// is now. Keys are nil when the prompt is shown but can't be answered
	// (docs/04, "Folder trust").
	TrustPrompt(screen string) (shown bool, keys []string)
}

// LaunchSpec is a launch the runner has already checked (docs/07): the
// folder is real, listed and under a root, the name is safe, and the
// permission mode is allowed and always set.
type LaunchSpec struct {
	Folder         string
	Name           string
	PermissionMode string
	Companions     []string // already made ready by the runner
	Prompt         string   // the opening prompt, already checked; "" for none
}

// ResumeSpec is a resume the runner has already checked: the session is
// resumable and not running, and Folder is its own recorded folder.
type ResumeSpec struct {
	SessionID      string
	Folder         string
	Name           string
	PermissionMode string
	Companions     []string
	Prompt         string // the next message, already checked; "" for none
}

// Command is what to run: an argument list and a directory, never a shell
// string (docs/07, "What a request can do").
type Command struct {
	Argv []string
	Dir  string
}

// Started is what goes back to the phone once a session is up.
type Started struct {
	SessionID string    `json:"session_id"`
	Name      string    `json:"name,omitempty"` // the name to look for in the agent's app
	URL       string    `json:"url,omitempty"`  // opens the session directly, where the agent has one
	StartedAt time.Time `json:"started_at,omitzero"`
}

// NotReady is a session that hasn't come up yet. Reason is the sentence
// used if it never does.
type NotReady struct {
	Reason string
}

func (n NotReady) Error() string { return n.Reason }

// Refused is a request the machine won't carry out. Message is the one
// sentence the phone shows; Code, when set, is one the phone acts on, such
// as "folder_not_trusted", and Flags go with it (docs/05).
type Refused struct {
	Code    string
	Message string
	Flags   []Flag
}

func (r Refused) Error() string { return r.Message }

// Refusef is a Refused with no code.
func Refusef(format string, args ...any) Refused {
	return Refused{Message: fmt.Sprintf(format, args...)}
}

// Capabilities is what a driver reports in the inventory, so that the phone
// can say "the laptop has no Claude Code" instead of letting a launch fail.
type Capabilities struct {
	Installed       bool     `json:"installed"`
	Version         string   `json:"version,omitempty"`
	LoggedIn        bool     `json:"logged_in"` // a session would start without asking anyone to log in
	PermissionModes []string `json:"permission_modes"`
	DefaultMode     string   `json:"default_permission_mode,omitempty"`
	CanResume       bool     `json:"can_resume"`
	Companions      []string `json:"companions,omitzero"` // the companions it can use
	OpeningPrompt   bool     `json:"opening_prompt"`      // a request from the phone may carry a prompt
	Problem         string   `json:"problem,omitempty"`   // one sentence, when something is wrong
}

// Trust is whether an agent will start in a folder without asking.
type Trust string

const (
	Trusted       Trust = "trusted"
	NotTrusted    Trust = "not_trusted"
	NotApplicable Trust = "not_applicable" // the agent has no idea of trust
)

// Severity is how much a flag matters.
type Severity string

const (
	Info Severity = "info"
	Warn Severity = "warn"
)

// Flag is one thing worth knowing before an agent starts in a folder
// (docs/03, "Safety checks"). It has the same shape whichever check raised
// it.
type Flag struct {
	Code     string   `json:"code"`
	Source   string   `json:"source"` // "folder", or a driver's name
	Severity Severity `json:"severity"`
	Message  string   `json:"message"`
}

// SessionState is whether a session is running or could be resumed.
type SessionState string

const (
	Running   SessionState = "running"
	Resumable SessionState = "resumable"
)

// Session is one conversation of an agent (docs/03, "What is reported per
// session"). Nothing from the conversation itself is here but its title.
type Session struct {
	Driver             string       `json:"driver"`
	ID                 string       `json:"session_id"`
	Folder             string       `json:"folder"`
	Title              string       `json:"title,omitempty"`
	Branch             string       `json:"branch,omitempty"`
	State              SessionState `json:"state"`
	Status             string       `json:"status,omitempty"` // idle, busy, waiting: running sessions only
	RemoteControl      bool         `json:"remote_control"`
	StartedByAgentBoot bool         `json:"started_by_agent_boot"`
	StartedAt          time.Time    `json:"started_at,omitzero"`
	LastActivityAt     time.Time    `json:"last_activity_at,omitzero"`
}
