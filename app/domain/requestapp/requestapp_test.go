package requestapp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jroedel/agent-boot/business/domain/driver"
	"github.com/jroedel/agent-boot/business/domain/driver/runner"
	"github.com/jroedel/agent-boot/business/sdk/eumaeus"
	"github.com/jroedel/agent-boot/business/sdk/eumaeus/eumaeustest"
)

// fakeRunner records what it was asked and answers as told.
type fakeRunner struct {
	mu       sync.Mutex
	launches []runner.Launch
	resumes  []runner.Resume
	stops    []string
	started  []runner.Record
	err      error
}

func (f *fakeRunner) Launch(_ context.Context, req runner.Launch) (runner.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.launches = append(f.launches, req)
	if f.err != nil {
		return runner.Result{}, f.err
	}

	return runner.Result{
		Started: driver.Started{SessionID: "8c1f2a9e-4b7d-4e2a-9f3c-6d5e1b0a7c42", Name: req.Name, URL: "https://claude.ai/code/session_x", StartedAt: time.Now()},
		ID:      "1a2b3c4d",
	}, nil
}

func (f *fakeRunner) Resume(_ context.Context, req runner.Resume) (runner.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.resumes = append(f.resumes, req)

	return runner.Result{Started: driver.Started{SessionID: req.SessionID, URL: "https://claude.ai/code/session_y"}, ID: "5e6f7a8b"}, f.err
}

func (f *fakeRunner) Stop(_ context.Context, key string) (runner.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.stops = append(f.stops, key)

	return runner.Record{SessionID: key, Name: "app"}, nil
}

func (f *fakeRunner) Started(context.Context) ([]runner.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.started, nil
}

type rig struct {
	srv   *eumaeustest.Server
	token string
	run   *fakeRunner
	app   *App
	scans int
	inv   string
	mu    sync.Mutex
}

func newRig(t *testing.T) *rig {
	t.Helper()

	srv := eumaeustest.New(t, "desk")
	r := &rig{srv: srv, token: srv.Token(), run: &fakeRunner{}, inv: `{"agent_boot_version":"v0.1.0","roots":[],"drivers":[],"folders":[],"sessions":[]}`}
	r.app = New(Config{
		Machine: "desk",
		Client:  eumaeus.New(r.srv.URL, r.token, "agent-boot/test", nil),
		Runner:  r.run,
		Inventory: func(_ context.Context, fresh bool) ([]byte, string, error) {
			r.mu.Lock()
			defer r.mu.Unlock()

			if fresh {
				r.scans++
			}

			return []byte(r.inv), r.inv, nil
		},
		RequestEvery:   5 * time.Millisecond,
		HeartbeatEvery: time.Hour,
		RetryBase:      time.Millisecond,
	})

	return r
}

// start runs the loop until the test ends, and returns what Run returned
// on a channel.
func (r *rig) start(t *testing.T) <-chan error {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	finished := make(chan struct{})

	go func() {
		done <- r.app.Run(ctx)
		close(finished)
	}()

	t.Cleanup(func() {
		cancel()
		<-finished
	})

	return done
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()

	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}

	t.Fatalf("never: %s", what)
}

func (r *rig) result(t *testing.T, id string) eumaeus.Result {
	t.Helper()

	var res eumaeus.Result

	eventually(t, "a result for "+id, func() bool {
		var ok bool
		res, ok = r.srv.Result(id)

		return ok
	})

	return res
}

func TestALaunchFromThePhoneStartsASessionAndSaysWhere(t *testing.T) {
	r := newRig(t)
	r.start(t)

	id := r.srv.Queue(eumaeus.Request{Kind: eumaeus.KindLaunch, Driver: "claude-code", Folder: "/opt/projects/app", Name: "app", PermissionMode: "plan", Companions: []string{"browser"}})
	res := r.result(t, id)

	if res.Status != eumaeus.Succeeded || res.Session == nil || res.Session.URL != "https://claude.ai/code/session_x" ||
		!res.Session.RemoteControl || res.Session.Attach != "agent-boot attach 1a2b3c4d" || res.Session.Name != "app" {
		t.Errorf("result = %+v %+v", res, res.Session)
	}

	r.run.mu.Lock()
	got := r.run.launches[0]
	r.run.mu.Unlock()

	if !got.FromPhone || got.Folder != "/opt/projects/app" || got.PermissionMode != "plan" || got.Companions[0] != "browser" || got.TrustFolder {
		t.Errorf("launch = %+v", got)
	}

	eventually(t, "a fresh scan after the request", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()

		return r.scans > 0
	})
}

func TestARefusalCarriesItsCodeAndTheFlags(t *testing.T) {
	r := newRig(t)
	r.run.err = driver.Refused{
		Code:    "folder_not_trusted",
		Message: "app isn't trusted by Claude Code on desk yet.",
		Flags:   []driver.Flag{{Code: "secrets_present", Source: "folder", Severity: driver.Warn, Message: ".env isn't ignored by git."}},
	}
	r.start(t)

	res := r.result(t, r.srv.Queue(eumaeus.Request{Kind: eumaeus.KindLaunch, Driver: "claude-code", Folder: "/opt/projects/app"}))

	if res.Status != eumaeus.Failed || res.Code != "folder_not_trusted" || len(res.Flags) != 1 || res.Flags[0].Severity != "warn" || res.Session != nil {
		t.Errorf("result = %+v", res)
	}
}

func TestASessionThatDidntComeUpSaysWhatItShowed(t *testing.T) {
	r := newRig(t)
	r.run.err = runner.Failure{Machine: "desk", Reason: "Claude Code exited.", Output: []string{"Not logged in"}}
	r.start(t)

	res := r.result(t, r.srv.Queue(eumaeus.Request{Kind: eumaeus.KindLaunch, Driver: "claude-code", Folder: "/opt/projects/app"}))
	if res.Status != eumaeus.Failed || !strings.Contains(res.Error, "Not logged in") {
		t.Errorf("result = %+v", res)
	}
}

func TestAnExpiredRequestIsNeverClaimed(t *testing.T) {
	r := newRig(t)
	created := time.Now().Add(-10 * time.Minute)
	id := r.srv.Queue(eumaeus.Request{Kind: eumaeus.KindLaunch, Driver: "claude-code", Folder: "/opt/projects/app", CreatedAt: created, ExpiresAt: created.Add(5 * time.Minute)})
	live := r.srv.Queue(eumaeus.Request{Kind: eumaeus.KindStop, Driver: "claude-code", SessionID: "s"})

	r.start(t)
	r.result(t, live)

	if r.srv.Claimed(id) {
		t.Error("an expired request was claimed")
	}
}

func TestExpiryIsJudgedByEumaeussClock(t *testing.T) {
	r := newRig(t)
	r.app.cfg.Now = func() time.Time { return time.Now().Add(time.Hour) } // this machine's clock runs an hour fast
	r.start(t)

	res := r.result(t, r.srv.Queue(eumaeus.Request{Kind: eumaeus.KindResume, Driver: "claude-code", SessionID: "s"}))
	if res.Status != eumaeus.Succeeded {
		t.Errorf("result = %+v", res)
	}
}

func TestOnlyASessionAgentBootStartedIsStoppedAndOnlyByItsID(t *testing.T) {
	r := newRig(t)
	r.run.started = []runner.Record{{SessionID: "mine", Name: "app", Driver: "claude-code"}}
	r.start(t)

	res := r.result(t, r.srv.Queue(eumaeus.Request{Kind: eumaeus.KindStop, Driver: "claude-code", SessionID: "app"}))
	if res.Status != eumaeus.Failed || !strings.Contains(res.Error, "won't be stopped") {
		t.Errorf("stop by name: %+v", res)
	}

	res = r.result(t, r.srv.Queue(eumaeus.Request{Kind: eumaeus.KindStop, Driver: "claude-code", SessionID: "mine"}))
	if res.Status != eumaeus.Succeeded || res.Session.SessionID != "mine" {
		t.Errorf("stop by ID: %+v", res)
	}

	r.run.mu.Lock()
	defer r.run.mu.Unlock()

	if len(r.run.stops) != 1 || r.run.stops[0] != "mine" {
		t.Errorf("stops = %q", r.run.stops)
	}
}

func TestAnUnknownKindIsRefusedInWords(t *testing.T) {
	r := newRig(t)
	r.start(t)

	res := r.result(t, r.srv.Queue(eumaeus.Request{Kind: "reboot", Driver: "claude-code"}))
	if res.Status != eumaeus.Failed || !strings.Contains(res.Error, `doesn't know a "reboot" request`) {
		t.Errorf("result = %+v", res)
	}
}

func TestTheInventoryIsSentAtStartAndAgainOnlyWhenItChanges(t *testing.T) {
	r := newRig(t)
	r.app.cfg.HeartbeatEvery = 5 * time.Millisecond
	r.start(t)

	eventually(t, "the inventory", func() bool { return len(r.srv.Inventory()) > 0 })
	eventually(t, "several heartbeats", func() bool { return r.srv.Calls("GET /machines/me") > 4 })

	if n := r.srv.Calls("PUT /machines/me/inventory"); n != 1 {
		t.Errorf("an unchanged inventory was sent %d times", n)
	}

	r.mu.Lock()
	r.inv = strings.Replace(r.inv, "v0.1.0", "v0.1.1", 1)
	r.mu.Unlock()

	eventually(t, "the changed inventory", func() bool { return strings.Contains(string(r.srv.Inventory()), "v0.1.1") })
}

// A session closed at the desk is sent within a poll, not at the next
// heartbeat, and only once: the fresh scan it causes takes the change in.
func TestASessionStartedOrEndedIsSentWithoutWaitingForTheHeartbeat(t *testing.T) {
	r := newRig(t)

	var ended bool // a session ended since the last scan

	r.app.cfg.SessionsChanged = func(context.Context) bool {
		r.mu.Lock()
		defer r.mu.Unlock()

		return ended
	}

	r.app.cfg.Inventory = func(_ context.Context, fresh bool) ([]byte, string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()

		if fresh {
			r.scans++

			if ended {
				r.inv = strings.Replace(r.inv, `"sessions":[]`, `"sessions":[{"driver":"claude-code","session_id":"s-closed","folder":"/work/app","state":"resumable"}]`, 1)
				ended = false
			}
		}

		return []byte(r.inv), r.inv, nil
	}

	r.start(t)

	eventually(t, "the first inventory", func() bool { return len(r.srv.Inventory()) > 0 })
	eventually(t, "several polls", func() bool { return r.srv.Calls("GET /machines/me/requests") > 5 })

	r.mu.Lock()
	scans := r.scans
	r.mu.Unlock()

	if n := r.srv.Calls("PUT /machines/me/inventory"); n != 1 || scans != 0 {
		t.Fatalf("with nothing started or ended: %d sends and %d fresh scans, want 1 and 0", n, scans)
	}

	r.mu.Lock()
	ended = true
	r.mu.Unlock()

	eventually(t, "the closed session on eumaeus", func() bool { return strings.Contains(string(r.srv.Inventory()), "s-closed") })

	polls := r.srv.Calls("GET /machines/me/requests")
	eventually(t, "several more polls", func() bool { return r.srv.Calls("GET /machines/me/requests") > polls+5 })

	r.mu.Lock()
	scans = r.scans
	r.mu.Unlock()

	if n := r.srv.Calls("PUT /machines/me/inventory"); n != 2 || scans != 1 {
		t.Errorf("after one session ended: %d sends and %d fresh scans, want 2 and 1", n, scans)
	}

	if n := r.srv.Calls("GET /machines/me"); n != 1 {
		t.Errorf("the heartbeat was asked %d times; the send shouldn't have waited for it", n)
	}
}

func TestARetiredComputerStops(t *testing.T) {
	r := newRig(t)
	r.srv.Retire()

	if err := <-r.start(t); !errors.Is(err, ErrRetired) {
		t.Errorf("err = %v", err)
	}
}

func TestAnOutageIsWaitedOut(t *testing.T) {
	r := newRig(t)
	r.srv.Fail("GET /machines/me", 503, 503, 502)
	r.start(t)

	res := r.result(t, r.srv.Queue(eumaeus.Request{Kind: eumaeus.KindResume, Driver: "claude-code", SessionID: "s"}))
	if res.Status != eumaeus.Succeeded {
		t.Errorf("result = %+v", res)
	}

	if n := r.srv.Calls("GET /machines/me"); n < 4 {
		t.Errorf("heartbeats = %d", n)
	}
}

func TestAResultIsSentAgainWhenEumaeusStumbles(t *testing.T) {
	r := newRig(t)
	r.srv.Fail("POST /machines/me/requests/{id}/result", 503)
	r.start(t)

	if res := r.result(t, r.srv.Queue(eumaeus.Request{Kind: eumaeus.KindResume, Driver: "claude-code", SessionID: "s"})); res.Status != eumaeus.Succeeded {
		t.Errorf("result = %+v", res)
	}
}

func TestBackoffDoublesToFiveMinutes(t *testing.T) {
	a := New(Config{RetryBase: 5 * time.Second})

	for _, tc := range []struct {
		failures int
		want     time.Duration
	}{{1, 10 * time.Second}, {3, 40 * time.Second}, {10, 5 * time.Minute}, {100, 5 * time.Minute}} {
		a.failures = tc.failures
		if got := a.backoff(); got < tc.want*4/5 || got > tc.want*6/5 {
			t.Errorf("after %d failures: %v, want about %v", tc.failures, got, tc.want)
		}
	}
}

func TestALongFailureIsClipped(t *testing.T) {
	got := clip(strings.Repeat("é", maxError))
	if len(got) > maxError+len("…") || !strings.HasSuffix(got, "…") {
		t.Errorf("len = %d", len(got))
	}
}

// TestAnOpeningPromptGoesToTheAgentAndNowhereElse follows a prompt from the
// claim's answer to the runner, and checks it was never in the list, never
// in a second answer, and never in the log, even at debug level.
func TestAnOpeningPromptGoesToTheAgentAndNowhereElse(t *testing.T) {
	const prompt = "Fix the flaky poll test; open a PR."

	r := newRig(t)

	var logged bytes.Buffer
	r.app.cfg.Log = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))

	id := r.srv.Queue(eumaeus.Request{Kind: eumaeus.KindLaunch, Driver: "claude-code", Folder: "/opt/projects/app", Prompt: prompt})

	// Listed by a client of its own, so the app's first poll isn't a 304.
	list, _, err := eumaeus.New(r.srv.URL, r.token, "agent-boot/test", nil).Requests(t.Context())
	if err != nil || len(list) != 1 || list[0].Prompt != "" {
		t.Fatalf("listed: %+v %v", list, err)
	}

	r.start(t)

	if res := r.result(t, id); res.Status != eumaeus.Succeeded {
		t.Fatalf("result = %+v", res)
	}

	r.run.mu.Lock()
	got := r.run.launches[0]
	r.run.mu.Unlock()

	if got.Prompt != prompt || !got.FromPhone {
		t.Errorf("launch = %+v", got)
	}

	if strings.Contains(logged.String(), "flaky") {
		t.Errorf("the prompt was logged:\n%s", logged.String())
	}

	if !strings.Contains(logged.String(), "opening_prompt=true") {
		t.Errorf("the log doesn't say there was a prompt:\n%s", logged.String())
	}

	req := eumaeus.Request{ID: "x", Kind: eumaeus.KindLaunch, Prompt: prompt}
	for _, printed := range []string{fmt.Sprintf("%v", req), fmt.Sprintf("%+v", req), fmt.Sprint(req)} {
		if strings.Contains(printed, "flaky") {
			t.Errorf("a printed request shows its prompt: %s", printed)
		}
	}
}

func TestStatsSayWhatHappenedLately(t *testing.T) {
	r := newRig(t)

	var changes int

	var mu sync.Mutex

	r.app.cfg.Changed = func() {
		mu.Lock()
		changes++
		mu.Unlock()

		_ = r.app.Stats() // must not deadlock: called with no lock held
	}

	r.srv.Fail("GET /machines/me", 503)
	r.start(t)

	eventually(t, "a failure noted", func() bool { return r.app.Stats().LastError != "" || !r.app.Stats().LastHeartbeat.IsZero() })
	r.result(t, r.srv.Queue(eumaeus.Request{Kind: eumaeus.KindResume, Driver: "claude-code", SessionID: "s"}))

	eventually(t, "the stats after a request", func() bool {
		s := r.app.Stats()
		return s.Machine == "desk" && !s.LastPoll.IsZero() && !s.LastHeartbeat.IsZero() && !s.LastInventory.IsZero() &&
			!s.LastRequest.IsZero() && s.FailingSince.IsZero() && s.LastError == ""
	})

	mu.Lock()
	defer mu.Unlock()

	if changes < 3 {
		t.Errorf("changed was called %d times", changes)
	}
}

func TestARetiredComputerSaysSoInItsStats(t *testing.T) {
	r := newRig(t)
	r.srv.Retire()
	<-r.start(t)

	if s := r.app.Stats(); !s.Retired || !strings.Contains(s.LastError, "Enroll it again") {
		t.Errorf("stats = %+v", s)
	}
}
