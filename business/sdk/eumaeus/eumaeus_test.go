package eumaeus_test

import (
	"errors"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jroedel/agent-boot/business/sdk/eumaeus"
	"github.com/jroedel/agent-boot/business/sdk/eumaeus/eumaeustest"
)

// TestTheRoutesAreTheContracts reads the vendored contract and fails when the
// client, or the fake it is tested against, calls or serves a route the
// contract doesn't list, or misses one it does. It is eumaeus's own route
// test (TestTheSpecLists… in its workbenchapp), from this side.
func TestTheRoutesAreTheContracts(t *testing.T) {
	spec, err := os.ReadFile("../../../docs/openapi-workbench.yaml")
	if err != nil {
		t.Fatal(err)
	}

	pathLine := regexp.MustCompile(`^  (/\S+):\s*$`)
	methodLine := regexp.MustCompile(`^    (get|put|post|patch|delete):\s*$`)

	var routes []string

	var path string

	inPaths := false

	for line := range strings.SplitSeq(string(spec), "\n") {
		switch {
		case line == "paths:":
			inPaths = true
		case inPaths && line != "" && !strings.HasPrefix(line, " "):
			inPaths = false
		case inPaths && pathLine.MatchString(line):
			path = pathLine.FindStringSubmatch(line)[1]
		case inPaths && methodLine.MatchString(line):
			routes = append(routes, strings.ToUpper(methodLine.FindStringSubmatch(line)[1])+" "+path)
		}
	}

	if len(routes) == 0 {
		t.Fatal("no routes found in the contract; has its layout changed?")
	}

	slices.Sort(routes)

	for name, got := range map[string][]string{"the client": eumaeus.Routes, "the fake": eumaeustest.Routes} {
		got = slices.Sorted(slices.Values(got))
		if !slices.Equal(got, routes) {
			t.Errorf("%s has routes %q, the contract %q", name, got, routes)
		}
	}
}

func TestEnrollingTradesTheCodeOnce(t *testing.T) {
	srv := eumaeustest.New(t, "desk")
	code := srv.Code()

	got, err := eumaeus.Claim(t.Context(), srv.URL, "agent-boot/test", strings.ToLower(code), "v0.1.0", nil)
	if err != nil {
		t.Fatal(err)
	}

	if got.Machine.Name != "desk" || !strings.HasPrefix(got.MachineToken, "wt_") {
		t.Errorf("claim = %+v", got)
	}

	_, err = eumaeus.Claim(t.Context(), srv.URL, "agent-boot/test", code, "v0.1.0", nil)
	if e, ok := errors.AsType[eumaeus.StatusError](err); !ok || e.Status != http.StatusConflict || !strings.Contains(e.Message, "already been used") {
		t.Errorf("second claim: %v", err)
	}
}

func TestAnUnchangedAnswerIsA304(t *testing.T) {
	srv := eumaeustest.New(t, "desk")
	c := eumaeus.New(srv.URL, srv.Token(), "agent-boot/test", nil)

	state, changed, err := c.Machine(t.Context())
	if err != nil || !changed || state.Machine.Name != "desk" || len(state.API.Serves) != 6 || state.InventoryReceivedAt != nil {
		t.Fatalf("first heartbeat: %+v %v %v", state, changed, err)
	}

	if _, changed, err := c.Machine(t.Context()); err != nil || changed {
		t.Errorf("second heartbeat: changed=%v err=%v", changed, err)
	}

	if list, changed, err := c.Requests(t.Context()); err != nil || !changed || len(list) != 0 {
		t.Errorf("first poll: %v %v %v", list, changed, err)
	}

	if _, changed, err := c.Requests(t.Context()); err != nil || changed {
		t.Errorf("second poll: changed=%v err=%v", changed, err)
	}

	srv.Queue(eumaeus.Request{Kind: eumaeus.KindStop, Driver: "claude-code", SessionID: "s"})

	if list, changed, err := c.Requests(t.Context()); err != nil || !changed || len(list) != 1 {
		t.Errorf("poll after a request: %v %v %v", list, changed, err)
	}
}

func TestARequestIsClaimedOnceAndAnsweredOnce(t *testing.T) {
	srv := eumaeustest.New(t, "desk")
	c := eumaeus.New(srv.URL, srv.Token(), "agent-boot/test", nil)
	id := srv.Queue(eumaeus.Request{Kind: eumaeus.KindLaunch, Driver: "claude-code", Folder: "/opt/projects/app"})

	req, err := c.ClaimRequest(t.Context(), id)
	if err != nil || req.Folder != "/opt/projects/app" || req.ExpiresAt.Sub(req.CreatedAt).Minutes() != 5 {
		t.Fatalf("claim: %+v %v", req, err)
	}

	if _, err := c.ClaimRequest(t.Context(), id); !isStatus(err, http.StatusConflict) {
		t.Errorf("second claim: %v", err)
	}

	bad := eumaeus.Result{Status: eumaeus.Failed}
	if err := c.PostResult(t.Context(), id, bad); !isStatus(err, http.StatusBadRequest) {
		t.Errorf("a failure with no sentence: %v", err)
	}

	ok := eumaeus.Result{Status: eumaeus.Succeeded, Session: &eumaeus.StartedSession{SessionID: "s", URL: "https://claude.ai/code/x"}}
	if err := c.PostResult(t.Context(), id, ok); err != nil {
		t.Fatal(err)
	}

	if got, _ := srv.Result(id); got.Session == nil || got.Session.URL != "https://claude.ai/code/x" {
		t.Errorf("result = %+v", got)
	}
}

func TestARetiredComputerGets401(t *testing.T) {
	srv := eumaeustest.New(t, "desk")
	c := eumaeus.New(srv.URL, srv.Token(), "agent-boot/test", nil)
	srv.Retire()

	if _, _, err := c.Machine(t.Context()); !errors.Is(err, eumaeus.ErrUnauthorized) {
		t.Errorf("err = %v", err)
	}
}

func TestOnlyBusyAndBrokenAreTemporary(t *testing.T) {
	srv := eumaeustest.New(t, "desk")
	c := eumaeus.New(srv.URL, srv.Token(), "agent-boot/test", nil)
	srv.Fail("GET /machines/me", 503, 429, 404)

	for _, want := range []bool{true, true, false} {
		_, _, err := c.Machine(t.Context())
		if e, ok := errors.AsType[eumaeus.StatusError](err); !ok || e.Temporary() != want {
			t.Errorf("err = %v, want temporary=%v", err, want)
		}
	}
}

func TestAnInventoryMissingARequiredFieldIsRefusedByName(t *testing.T) {
	srv := eumaeustest.New(t, "desk")
	c := eumaeus.New(srv.URL, srv.Token(), "agent-boot/test", nil)

	err := c.PutInventory(t.Context(), []byte(`{"agent_boot_version":"v0.1.0","roots":[],"drivers":[{"name":"claude-code"}],"folders":[],"sessions":[]}`))
	if e, ok := errors.AsType[eumaeus.StatusError](err); !ok || e.Field != "drivers[0].logged_in" {
		t.Errorf("err = %v", err)
	}
}

func isStatus(err error, status int) bool {
	e, ok := errors.AsType[eumaeus.StatusError](err)
	return ok && e.Status == status
}

func TestAStatusEumaeusDoesntKnowIsRefused(t *testing.T) {
	srv := eumaeustest.New(t, "desk")
	c := eumaeus.New(srv.URL, srv.Token(), "agent-boot/test", nil)

	err := c.PutInventory(t.Context(), []byte(`{"agent_boot_version":"v0.1.0","roots":[],"drivers":[],"folders":[],
		"sessions":[{"driver":"claude-code","session_id":"s","folder":"/x","state":"running","status":"shell"}]}`))
	if e, ok := errors.AsType[eumaeus.StatusError](err); !ok || e.Field != "sessions[0].status" {
		t.Errorf("err = %v", err)
	}
}
