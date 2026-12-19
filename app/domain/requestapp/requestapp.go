// Package requestapp is agent-boot's side of the conversation with eumaeus
// (docs/02-architecture.md, "The daemon loop"; docs/05-eumaeus-api.md): it
// asks for requests about every five seconds, turns each one into a call to
// the runner and the runner's answer into a result, sends the heartbeat and
// the inventory at their slower pace, and backs off when eumaeus can't be
// reached. With each poll it also asks whether a session has started or
// ended at the desk, and when one has, it sends the inventory at once.
//
// A request is handled exactly as `agent-boot launch` handles one typed at
// the desk, with one difference: it is marked as coming from the phone, so
// the runner applies the checks that only the phone gets (docs/07), among
// them whether this machine takes an opening prompt from the phone.
//
// The prompt, when a request has one, goes from the claim's answer to the
// runner and nowhere else. Nothing here logs a request whole, and
// eumaeus.Request prints and logs itself without it.
package requestapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jroedel/agent-boot/business/domain/driver"
	"github.com/jroedel/agent-boot/business/domain/driver/runner"
	"github.com/jroedel/agent-boot/business/sdk/eumaeus"
)

// The pace (docs/05, "How fast a phone request is picked up").
const (
	RequestEvery   = 5 * time.Second
	HeartbeatEvery = time.Minute
	InventoryEvery = 15 * time.Minute

	// maxBackoff caps the wait after failures (docs/05, "Errors and backoff").
	maxBackoff = 5 * time.Minute

	// maxError bounds the sentence sent back for a failure. A failed launch
	// carries the end of the agent's terminal, and the phone shows a
	// sentence, not a page.
	maxError = 2000
)

// ErrRetired is returned by Run when eumaeus refuses this machine's token.
// The contract makes that terminal: the computer was retired on eumaeus, or
// the token is unknown, and only enrolling again helps.
var ErrRetired = errors.New("eumaeus refused this machine's token: it was retired on the Workbench page, or the token is unknown. Enroll it again with a new code: agent-boot enroll <code>")

// Runner is what a request turns into: the runner's launch, resume and stop.
type Runner interface {
	Launch(ctx context.Context, req runner.Launch) (runner.Result, error)
	Resume(ctx context.Context, req runner.Resume) (runner.Result, error)
	Stop(ctx context.Context, key string) (runner.Record, error)
	Started(ctx context.Context) ([]runner.Record, error)
}

// Config is what the app needs.
type Config struct {
	Machine string // this machine's name, for sentences
	Client  *eumaeus.Client
	Runner  Runner

	// Inventory is the inventory as JSON and its hash. fresh asks for a new
	// scan, which is what happens right after a request, so that the phone
	// sees the new session at once; otherwise the last scan will do.
	Inventory func(ctx context.Context, fresh bool) (body []byte, hash string, err error)

	// SessionsChanged, when set, reports whether a session has started or
	// ended since the last scan. It is asked with every poll, so it must be
	// cheap; when it says yes, a fresh inventory is sent, as after a request,
	// so that a session closed at the desk can be resumed from the phone at
	// once (docs/03-inventory.md, "Searching").
	SessionsChanged func(ctx context.Context) bool

	Log *slog.Logger
	Now func() time.Time

	// Busy, when set, is held from a request's claim until its result is
	// sent, so that the daemon can wait for it before exiting for an update.
	Busy sync.Locker

	// Changed, when set, is called after anything in Stats changes other
	// than the time of the last poll, so that `agent-boot status` can be
	// told without a write every five seconds. Never called with a lock held.
	Changed func()

	// The pace; the constants above unless a test shortens them.
	RequestEvery   time.Duration
	HeartbeatEvery time.Duration
	InventoryEvery time.Duration
	RetryBase      time.Duration // the first wait after a failure, doubled each time
}

// Stats is what the conversation has done lately, for `agent-boot status`
// (docs/09). Times are this machine's.
type Stats struct {
	Machine       string    `json:"machine,omitempty"` // the name eumaeus knows this machine by
	LastPoll      time.Time `json:"last_poll,omitzero"`
	LastHeartbeat time.Time `json:"last_heartbeat,omitzero"`
	LastInventory time.Time `json:"last_inventory,omitzero"`
	LastRequest   time.Time `json:"last_request,omitzero"`
	FailingSince  time.Time `json:"failing_since,omitzero"`
	LastError     string    `json:"last_error,omitempty"`
	Retired       bool      `json:"retired,omitempty"`
}

// App is one machine's conversation with eumaeus.
type App struct {
	cfg Config

	mu    sync.Mutex
	stats Stats

	offset    time.Duration // eumaeus's clock minus ours, from the last heartbeat
	nextBeat  time.Time
	failures  int
	pending   []eumaeus.Request
	sentHash  string
	sentAt    time.Time
	wantsInv  bool // eumaeus has no inventory from this machine
	firstBeat bool
}

// New makes the app.
func New(cfg Config) *App {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}

	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	if cfg.RequestEvery == 0 {
		cfg.RequestEvery = RequestEvery
	}

	if cfg.HeartbeatEvery == 0 {
		cfg.HeartbeatEvery = HeartbeatEvery
	}

	if cfg.InventoryEvery == 0 {
		cfg.InventoryEvery = InventoryEvery
	}

	if cfg.RetryBase == 0 {
		cfg.RetryBase = RequestEvery
	}

	return &App{cfg: cfg}
}

// Stats is what the conversation has done lately.
func (a *App) Stats() Stats {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.stats
}

// note changes the stats and, unless only the poll time moved, says so. The
// first poll counts as a change, so that status never says "never" for long.
func (a *App) note(fn func(*Stats)) {
	a.mu.Lock()
	before := a.stats
	fn(&a.stats)
	after := a.stats
	a.mu.Unlock()

	if !before.LastPoll.IsZero() {
		before.LastPoll, after.LastPoll = time.Time{}, time.Time{}
	}
	if before != after && a.cfg.Changed != nil {
		a.cfg.Changed()
	}
}

// Heartbeat asks eumaeus once, as the daemon does at start before a new
// version passes probation (docs/08). It returns what eumaeus said.
func (a *App) Heartbeat(ctx context.Context) error {
	err := a.heartbeat(ctx)

	// Due again at once, so that Run's first turn also sends the inventory,
	// which goes with a heartbeat.
	a.nextBeat = time.Time{}

	return err
}

// Run talks to eumaeus until ctx ends, or until eumaeus refuses the token,
// when it returns ErrRetired.
func (a *App) Run(ctx context.Context) error {
	wait := time.NewTimer(0)
	defer wait.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-wait.C:
		}

		err := a.tick(ctx)

		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, eumaeus.ErrUnauthorized):
			a.note(func(s *Stats) { s.Retired, s.LastError = true, ErrRetired.Error() })
			return ErrRetired
		case err != nil:
			a.note(func(s *Stats) {
				if s.FailingSince.IsZero() {
					s.FailingSince = a.cfg.Now()
				}

				s.LastError = err.Error()
			})

			a.failures++
			if a.failures == 1 {
				a.cfg.Log.Warn("eumaeus can't be reached; trying again, less often until it answers", "err", err)
			} else {
				a.cfg.Log.Debug("eumaeus still can't be reached", "failures", a.failures, "err", err)
			}

			wait.Reset(a.backoff())
		default:
			a.note(func(s *Stats) { s.FailingSince, s.LastError, s.LastPoll = time.Time{}, "", a.cfg.Now() })

			if a.failures > 0 {
				a.cfg.Log.Info("eumaeus is answering again", "after_failures", a.failures)
				a.failures = 0
			}

			wait.Reset(a.cfg.RequestEvery)
		}
	}
}

// backoff is the wait after the latest failure: doubling from RetryBase,
// capped at five minutes, with a fifth either way of jitter so that machines
// that lost eumaeus together don't come back together.
func (a *App) backoff() time.Duration {
	d := a.cfg.RetryBase << min(a.failures, 16)
	d = min(d, maxBackoff)

	return d - d/5 + rand.N(2*d/5+1)
}

// tick is one turn of the loop: the heartbeat and the inventory when they
// are due, or the inventory alone when a session has started or ended, then
// the requests.
func (a *App) tick(ctx context.Context) error {
	switch {
	case !a.cfg.Now().Before(a.nextBeat):
		if err := a.heartbeat(ctx); err != nil {
			return err
		}

		// A session that started or ended is in this scan too, so that it
		// isn't sent once now and noticed again on the next turn.
		fresh := a.cfg.SessionsChanged != nil && a.cfg.SessionsChanged(ctx)
		if err := a.sendInventory(ctx, fresh); err != nil {
			return err
		}
	case a.cfg.SessionsChanged != nil && a.cfg.SessionsChanged(ctx):
		if err := a.sendInventory(ctx, true); err != nil {
			return err
		}
	}

	return a.requests(ctx)
}

func (a *App) heartbeat(ctx context.Context) error {
	sent := a.cfg.Now()

	state, changed, err := a.cfg.Client.Machine(ctx)
	if err != nil {
		return err
	}

	a.nextBeat = sent.Add(a.cfg.HeartbeatEvery)

	if !a.firstBeat {
		a.firstBeat = true
		a.cfg.Log.Info("eumaeus knows this machine", "as", state.Machine.Name)
	}

	a.note(func(s *Stats) {
		s.LastHeartbeat = a.cfg.Now()
		if changed {
			s.Machine = state.Machine.Name
		}
	})

	if changed {
		a.wantsInv = state.InventoryReceivedAt == nil
		a.setClock(sent, state.ServerTime)
	}

	return nil
}

// setClock remembers how far eumaeus's clock is from ours, so that a
// request's expiry is judged by the clock that set it. A machine whose clock
// runs fast would otherwise drop every request as expired.
func (a *App) setClock(sent, server time.Time) {
	if server.IsZero() {
		return
	}

	offset := server.Sub(sent)
	if offset.Abs() < 2*time.Second { // the round trip, not the clock
		offset = 0
	}

	if offset.Abs() > time.Minute && (a.offset-offset).Abs() > time.Minute {
		a.cfg.Log.Warn("this machine's clock is off from eumaeus's; requests are judged by eumaeus's", "off_by", offset.Round(time.Second))
	}

	a.offset = offset
}

// now is the time by eumaeus's clock.
func (a *App) now() time.Time { return a.cfg.Now().Add(a.offset) }

// sendInventory sends the inventory when it has changed, when eumaeus has
// none, or when the last was sent fifteen minutes ago, so that eumaeus can
// tell "nothing changed" from "gone quiet" (docs/02).
func (a *App) sendInventory(ctx context.Context, fresh bool) error {
	body, hash, err := a.cfg.Inventory(ctx, fresh)
	if err != nil {
		// A scan that failed is this machine's trouble, not eumaeus's, and
		// the scanner has said so in the log.
		return nil
	}

	if hash == a.sentHash && !a.wantsInv && a.cfg.Now().Sub(a.sentAt) < a.cfg.InventoryEvery {
		return nil
	}

	err = a.cfg.Client.PutInventory(ctx, body)
	if e, ok := errors.AsType[eumaeus.StatusError](err); ok && !e.Temporary() {
		// eumaeus refused what this version sends. Sending it again won't
		// help and must not hold up the requests; a newer inventory, or the
		// next fifteen minutes, will try again.
		a.cfg.Log.Error("eumaeus refused the inventory; this is a bug in agent-boot or in eumaeus", "status", e.Status, "field", e.Field, "err", e.Message)

		err = nil
	}

	if err != nil {
		return err
	}

	a.sentHash, a.sentAt, a.wantsInv = hash, a.cfg.Now(), false
	a.note(func(s *Stats) { s.LastInventory = a.sentAt })

	return nil
}

// requests takes the waiting requests, one at a time and oldest first
// (docs/02, "One request at a time").
func (a *App) requests(ctx context.Context) error {
	list, changed, err := a.cfg.Client.Requests(ctx)
	if err != nil {
		return err
	}

	if changed {
		a.pending = list
	}

	for len(a.pending) > 0 {
		if err := a.take(ctx, a.pending[0]); err != nil {
			return err
		}

		a.pending = a.pending[1:]
	}

	return nil
}

// take claims one request, does it and reports how it ended. It returns an
// error only when the claim couldn't be made, so that the request is tried
// again; once claimed, a request is never done twice.
func (a *App) take(ctx context.Context, listed eumaeus.Request) error {
	if !a.now().Before(listed.ExpiresAt) {
		return nil
	}

	if a.cfg.Busy != nil {
		a.cfg.Busy.Lock()
		defer a.cfg.Busy.Unlock()
	}

	req, err := a.cfg.Client.ClaimRequest(ctx, listed.ID)
	if e, ok := errors.AsType[eumaeus.StatusError](err); ok && (e.Status == http.StatusConflict || e.Status == http.StatusNotFound) {
		a.cfg.Log.Debug("a request was taken or expired before it could be claimed", "request", listed.ID)
		return nil
	}

	if err != nil {
		return err
	}

	log := a.cfg.Log.With("request", req.ID, "kind", req.Kind, "driver", req.Driver)
	log.Info("request claimed", "folder", req.Folder, "session", req.SessionID, "opening_prompt", req.Prompt != "")

	result := a.Handle(ctx, req)

	if result.Status == eumaeus.Succeeded {
		log.Info("request succeeded")
	} else {
		log.Warn("request failed", "code", result.Code, "err", result.Error)
	}

	a.report(ctx, log, req.ID, result)
	a.note(func(s *Stats) { s.LastRequest = a.cfg.Now() })

	// Right after every request, so the phone sees the new session at once.
	if err := a.sendInventory(ctx, true); err != nil {
		log.Debug("sending the inventory after the request failed; the next heartbeat will", "err", err)
	}

	return nil
}

// report posts the result, trying again a few times over a few seconds,
// because somebody is waiting for it. eumaeus gives a claimed request three
// minutes before it tells the phone the computer stopped answering.
func (a *App) report(ctx context.Context, log *slog.Logger, id string, result eumaeus.Result) {
	for attempt := range 4 {
		err := a.cfg.Client.PostResult(ctx, id, result)
		if err == nil {
			return
		}

		e, isStatus := errors.AsType[eumaeus.StatusError](err)
		if errors.Is(err, eumaeus.ErrUnauthorized) || (isStatus && !e.Temporary()) {
			log.Error("eumaeus refused the result", "err", err)
			return
		}

		if attempt == 3 {
			log.Error("the result couldn't be sent to eumaeus; the phone will hear the computer stopped answering", "err", err)
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(a.cfg.RetryBase << attempt):
		}
	}
}

// Handle does one claimed request and says how it ended.
func (a *App) Handle(ctx context.Context, req eumaeus.Request) eumaeus.Result {
	if !a.now().Before(req.ExpiresAt) {
		return a.refused("The request reached %s after it had expired, so nothing was done. Ask again.", a.cfg.Machine)
	}

	switch req.Kind {
	case eumaeus.KindLaunch:
		if req.Folder == "" {
			return a.refused("A launch needs a folder, and this one named none.")
		}

		res, err := a.cfg.Runner.Launch(ctx, runner.Launch{
			Driver:         req.Driver,
			Folder:         req.Folder,
			Name:           req.Name,
			PermissionMode: req.PermissionMode,
			Companions:     req.Companions,
			Prompt:         req.Prompt,
			TrustFolder:    req.TrustFolder,
			FromPhone:      true,
		})

		return a.result(res, err)

	case eumaeus.KindResume:
		if req.SessionID == "" {
			return a.refused("A resume needs a session, and this one named none.")
		}

		res, err := a.cfg.Runner.Resume(ctx, runner.Resume{
			Driver:         req.Driver,
			SessionID:      req.SessionID,
			Name:           req.Name,
			PermissionMode: req.PermissionMode,
			Companions:     req.Companions,
			Prompt:         req.Prompt,
			TrustFolder:    req.TrustFolder,
			FromPhone:      true,
		})

		return a.result(res, err)

	case eumaeus.KindStop:
		return a.stop(ctx, req)

	default:
		return a.refused("agent-boot on %s doesn't know a %q request; it may need updating.", a.cfg.Machine, req.Kind)
	}
}

// stop stops a session this agent-boot started, named by its session ID
// only. At the desk, stop also takes a name; from the phone it takes the
// ID, so a name that happens to match never stops the wrong session.
func (a *App) stop(ctx context.Context, req eumaeus.Request) eumaeus.Result {
	if req.SessionID == "" {
		return a.refused("A stop needs a session, and this one named none.")
	}

	started, err := a.cfg.Runner.Started(ctx)
	if err != nil {
		return a.failed(err)
	}

	known := false

	for _, rec := range started {
		if rec.SessionID == req.SessionID && rec.Driver == req.Driver {
			known = true
		}
	}

	if !known {
		return a.refused("Session %s isn't running on %s as one agent-boot started, so it won't be stopped from the phone.", req.SessionID, a.cfg.Machine)
	}

	rec, err := a.cfg.Runner.Stop(ctx, req.SessionID)
	if err != nil {
		return a.failed(err)
	}

	return eumaeus.Result{Status: eumaeus.Succeeded, Session: &eumaeus.StartedSession{SessionID: rec.SessionID, Name: rec.Name, RemoteControl: true}}
}

// result turns the runner's answer into a result.
func (a *App) result(res runner.Result, err error) eumaeus.Result {
	if err != nil {
		return a.failed(err)
	}

	return eumaeus.Result{
		Status: eumaeus.Succeeded,
		Session: &eumaeus.StartedSession{
			SessionID:     res.SessionID,
			Name:          res.Name,
			RemoteControl: true,
			URL:           res.URL,
			StartedAt:     res.StartedAt,
			// By the short ID, which is unique and has no spaces, rather
			// than by the name, which may have both.
			Attach: "agent-boot attach " + res.ID,
		},
	}
}

// failed is a failure's result. A refusal carries its code and the folder's
// flags, so the phone can act on it; a session that didn't come up carries
// the runner's sentence with the end of its terminal; anything else gets a
// sentence that names the machine and where to look.
func (a *App) failed(err error) eumaeus.Result {
	if r, ok := errors.AsType[driver.Refused](err); ok {
		res := eumaeus.Result{Status: eumaeus.Failed, Error: clip(r.Message), Code: r.Code}
		for _, f := range r.Flags {
			res.Flags = append(res.Flags, eumaeus.Flag{Code: f.Code, Source: f.Source, Severity: string(f.Severity), Message: f.Message})
		}

		return res
	}

	if f, ok := errors.AsType[runner.Failure](err); ok {
		return eumaeus.Result{Status: eumaeus.Failed, Error: clip(f.Error())}
	}

	return a.refused("Something went wrong on %s: %v. agent-boot's journal there has the details.", a.cfg.Machine, err)
}

func (a *App) refused(format string, args ...any) eumaeus.Result {
	return eumaeus.Result{Status: eumaeus.Failed, Error: clip(fmt.Sprintf(format, args...))}
}

// clip shortens s to maxError bytes, on a character boundary.
func clip(s string) string {
	if len(s) <= maxError {
		return s
	}

	s = s[:maxError]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}

	return s + "…"
}
