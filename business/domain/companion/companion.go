// Package companion is what an agent can have beside it, such as a browser
// it drives (docs/04-drivers.md, "Companions: a browser for the agent").
//
// A companion is not a driver: it has no sessions to list, resume or stop,
// and nobody starts one on its own. It exists for an agent's session, so it
// gets a smaller interface of its own. A driver says which companions it can
// use; the runner makes sure a companion is up before starting the agent
// that asked for it, which is the fix for "it only works if Chrome was
// already open".
package companion

import "context"

// Companion is one thing an agent can have beside it.
type Companion interface {
	// Name is the companion's name, as requests say it: "browser".
	Name() string

	// Check reports whether the companion can be used right now. It is
	// reported in the inventory, so that the phone can say "no browser:
	// nobody is logged into the desktop" before anyone asks for one.
	Check(ctx context.Context) Availability

	// Ensure makes sure the companion is running, starting it if not. An
	// error is a sentence a person can act on.
	Ensure(ctx context.Context) error
}

// Unavailable is a companion that can't be had now; Problem is the sentence
// that says why, which the runner hands on as a refusal.
type Unavailable struct {
	Problem string
}

func (u Unavailable) Error() string { return u.Problem }

// Availability is whether a companion can be used now, and why not.
type Availability struct {
	Available bool   `json:"available"`
	Problem   string `json:"problem,omitempty"` // one sentence, when it isn't
}
