// Package eumaeustest is a fake eumaeus that serves the Workbench API as
// its contract (docs/openapi-workbench.yaml) describes it, for agent-boot's
// tests. It is strict where eumaeus is strict: a single-use code, a single
// claim per request, expiry, a terminal 401 once the computer is retired,
// and a 400 naming the field when an inventory or a result is missing one
// the contract requires. What it doesn't do is anything eumaeus does for the
// phone.
package eumaeustest

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jroedel/agent-boot/business/sdk/eumaeus"
)

// Server is a fake eumaeus. Its URL is what agent-boot's config would hold
// as eumaeus_url.
type Server struct {
	*httptest.Server

	mu         sync.Mutex
	now        func() time.Time
	machine    eumaeus.MachineRef
	codes      map[string]bool // unclaimed enrollment codes
	token      string
	retired    bool
	requests   []*entry
	inventory  []byte
	receivedAt *time.Time
	calls      map[string]int
	fail       map[string][]int // route → statuses to answer with, in turn
}

type entry struct {
	req     eumaeus.Request
	claimed bool
	result  *eumaeus.Result
}

// Routes are the routes the fake serves, as the contract writes them.
var Routes = []string{
	"POST /enrollments/claim",
	"GET /machines/me",
	"PUT /machines/me/inventory",
	"GET /machines/me/requests",
	"POST /machines/me/requests/{id}/claim",
	"POST /machines/me/requests/{id}/result",
}

// New starts a fake eumaeus that knows one computer, called name, which is
// not yet enrolled. It is closed when the test ends.
func New(t interface{ Cleanup(func()) }, name string) *Server {
	s := &Server{
		now:     time.Now,
		machine: eumaeus.MachineRef{ID: "01JDX4Q2V8T5M3N6P9R2S7W1Y4", Name: name},
		codes:   map[string]bool{},
		calls:   map[string]int{},
		fail:    map[string][]int{},
	}

	mux := http.NewServeMux()
	for _, r := range Routes {
		method, path, _ := strings.Cut(r, " ")
		mux.HandleFunc(method+" "+eumaeus.Path+path, s.route(r))
	}

	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)

	return s
}

// Code issues a one-time enrollment code, as the /workbench/ page does.
func (s *Server) Code() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	code := strings.ToUpper(rand.Text()[:4] + "-" + rand.Text()[:4])
	s.codes[code] = true

	return code
}

// Token enrolls the computer without a code and returns its token, for a
// test that is about something after enrollment.
func (s *Server) Token() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.token = "wt_" + rand.Text()
	s.retired = false

	return s.token
}

// Retire retires the computer: its token gets 401 from now on.
func (s *Server) Retire() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.retired = true
}

// Queue queues a request, filling in what eumaeus would: an id, the times,
// and an expiry five minutes on. It returns the id. A prompt on a stop, or
// over 8192 bytes, is the test's mistake: eumaeus refuses both before
// queueing.
func (s *Server) Queue(req eumaeus.Request) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if req.Prompt != "" && (req.Kind == eumaeus.KindStop || len(req.Prompt) > 8192) {
		panic("eumaeus would never queue this prompt")
	}

	if req.ID == "" {
		req.ID = fmt.Sprintf("01JDX5B7K2M9Q4T8V3W6Y1Z%03d", len(s.requests))
	}

	if req.CreatedAt.IsZero() {
		req.CreatedAt = s.now().UTC().Truncate(time.Second)
	}

	if req.ExpiresAt.IsZero() {
		req.ExpiresAt = req.CreatedAt.Add(5 * time.Minute)
	}

	s.requests = append(s.requests, &entry{req: req})

	return req.ID
}

// Result is the result posted for a request, if one has been.
func (s *Server) Result(id string) (eumaeus.Result, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, e := range s.requests {
		if e.req.ID == id && e.result != nil {
			return *e.result, true
		}
	}

	return eumaeus.Result{}, false
}

// Claimed reports whether a request was claimed.
func (s *Server) Claimed(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, e := range s.requests {
		if e.req.ID == id {
			return e.claimed
		}
	}

	return false
}

// Inventory is the last inventory received, as sent.
func (s *Server) Inventory() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.inventory)
}

// Calls is how many times a route has been called, as the contract writes
// it ("GET /machines/me").
func (s *Server) Calls(route string) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.calls[route]
}

// Fail makes the next calls to route answer with these statuses, one each,
// before it behaves again.
func (s *Server) Fail(route string, statuses ...int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.fail[route] = append(s.fail[route], statuses...)
}

func (s *Server) route(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()

		s.calls[name]++

		if q := s.fail[name]; len(q) > 0 {
			s.fail[name] = q[1:]
			writeError(w, q[0], "The fake was told to fail this call.", "")

			return
		}

		if name == "POST /enrollments/claim" {
			s.claim(w, r)
			return
		}

		if s.token == "" || s.retired || r.Header.Get("Authorization") != "Bearer "+s.token {
			writeError(w, http.StatusUnauthorized, "This computer isn't enrolled, or was retired. Enroll it again with a new code.", "")
			return
		}

		switch name {
		case "GET /machines/me":
			s.machineState(w, r)
		case "PUT /machines/me/inventory":
			s.putInventory(w, r)
		case "GET /machines/me/requests":
			s.list(w, r)
		case "POST /machines/me/requests/{id}/claim":
			s.claimRequest(w, r.PathValue("id"))
		case "POST /machines/me/requests/{id}/result":
			s.postResult(w, r)
		}
	}
}

func (s *Server) claim(w http.ResponseWriter, r *http.Request) {
	var req eumaeus.ClaimRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Code == "" {
		writeError(w, http.StatusBadRequest, "That isn't an enrolment claim.", "code")
		return
	}

	code := strings.ToUpper(strings.TrimSpace(req.Code))

	unclaimed, known := s.codes[code]
	switch {
	case !known:
		writeError(w, http.StatusNotFound, "That enrolment code doesn't exist or has expired. Issue another on the Workbench page.", "")
		return
	case !unclaimed:
		writeError(w, http.StatusConflict, "That enrolment code has already been used. Issue another on the Workbench page.", "")
		return
	}

	s.codes[code] = false
	s.token = "wt_" + rand.Text()
	s.retired = false

	writeJSON(w, http.StatusOK, eumaeus.ClaimResponse{Machine: s.machine, MachineToken: s.token})
}

func (s *Server) machineState(w http.ResponseWriter, r *http.Request) {
	state := eumaeus.MachineState{
		Machine:             s.machine,
		PendingRequests:     len(s.waiting()),
		InventoryReceivedAt: s.receivedAt,
		API:                 eumaeus.APIInfo{Serves: Routes},
	}

	// The ETag covers everything but server_time, as the contract says.
	tag := etag(state)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	state.ServerTime = s.now().UTC()

	w.Header().Set("ETag", tag)
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	list := eumaeus.RequestList{Requests: []eumaeus.Request{}}
	for _, e := range s.waiting() {
		listed := e.req
		listed.Prompt = "" // only ever in the claim's answer
		list.Requests = append(list.Requests, listed)
	}

	tag := etag(list)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	w.Header().Set("ETag", tag)
	writeJSON(w, http.StatusOK, list)
}

// waiting is the queued, unclaimed, unexpired requests, oldest first.
func (s *Server) waiting() []*entry {
	var out []*entry

	for _, e := range s.requests {
		if !e.claimed && s.now().Before(e.req.ExpiresAt) {
			out = append(out, e)
		}
	}

	return out
}

func (s *Server) claimRequest(w http.ResponseWriter, id string) {
	i := slices.IndexFunc(s.requests, func(e *entry) bool { return e.req.ID == id })
	if i < 0 {
		writeError(w, http.StatusNotFound, "There is no such request for this computer.", "")
		return
	}

	e := s.requests[i]
	if e.claimed || !s.now().Before(e.req.ExpiresAt) {
		writeError(w, http.StatusConflict, "That request was already claimed, or has expired.", "")
		return
	}

	// The prompt goes out in this answer and is cleared as the claim is
	// recorded, so it is sent once.
	e.claimed = true
	writeJSON(w, http.StatusOK, e.req)
	e.req.Prompt = ""
}

func (s *Server) postResult(w http.ResponseWriter, r *http.Request) {
	i := slices.IndexFunc(s.requests, func(e *entry) bool { return e.req.ID == r.PathValue("id") })
	if i < 0 {
		writeError(w, http.StatusNotFound, "There is no such request for this computer.", "")
		return
	}

	e := s.requests[i]
	if !e.claimed || e.result != nil {
		writeError(w, http.StatusConflict, "That request isn't claimed, or already has its result.", "")
		return
	}

	var res eumaeus.Result
	if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
		writeError(w, http.StatusBadRequest, "That isn't a result.", "")
		return
	}

	if field := checkResult(res); field != "" {
		writeError(w, http.StatusBadRequest, "The result is missing something or has something wrong.", field)
		return
	}

	e.result = &res
	w.WriteHeader(http.StatusNoContent)
}

func checkResult(res eumaeus.Result) string {
	switch {
	case res.Status != eumaeus.Succeeded && res.Status != eumaeus.Failed:
		return "status"
	case res.Status == eumaeus.Failed && res.Error == "":
		return "error"
	case res.Session != nil && res.Session.SessionID == "":
		return "session.session_id"
	case res.Session != nil && res.Session.URL != "" && !strings.HasPrefix(res.Session.URL, "https://"):
		return "session.url"
	}

	return ""
}

func (s *Server) putInventory(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 256<<10+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "The inventory couldn't be read.", "")
		return
	}

	if len(body) > 256<<10 {
		writeError(w, http.StatusRequestEntityTooLarge, "The inventory is larger than 256 KiB.", "")
		return
	}

	if field := checkInventory(body); field != "" {
		writeError(w, http.StatusBadRequest, "The inventory is missing a field or has one that isn't valid.", field)
		return
	}

	now := s.now().UTC()
	s.inventory, s.receivedAt = body, &now

	w.WriteHeader(http.StatusNoContent)
}

// checkInventory names the first field the contract requires that the
// inventory lacks, or "" when it has them all. Fields it doesn't know are
// ignored, as eumaeus ignores them.
func checkInventory(body []byte) string {
	var inv struct {
		AgentBootVersion *string           `json:"agent_boot_version"`
		Roots            *[]string         `json:"roots"`
		Drivers          *[]map[string]any `json:"drivers"`
		Companions       []map[string]any  `json:"companions"`
		Folders          *[]map[string]any `json:"folders"`
		Sessions         *[]map[string]any `json:"sessions"`
	}

	if err := json.Unmarshal(body, &inv); err != nil {
		return "(body)"
	}

	switch {
	case inv.AgentBootVersion == nil:
		return "agent_boot_version"
	case inv.Roots == nil:
		return "roots"
	case inv.Drivers == nil:
		return "drivers"
	case inv.Folders == nil:
		return "folders"
	case inv.Sessions == nil:
		return "sessions"
	}

	for _, c := range []struct {
		name     string
		items    []map[string]any
		required []string
	}{
		{"drivers", *inv.Drivers, []string{"name", "logged_in", "permission_modes"}},
		{"companions", inv.Companions, []string{"name", "available"}},
		{"folders", *inv.Folders, []string{"path", "name", "last_activity_at"}},
		{"sessions", *inv.Sessions, []string{"driver", "session_id", "folder", "state"}},
	} {
		for i, item := range c.items {
			for _, f := range c.required {
				if _, ok := item[f]; !ok {
					return fmt.Sprintf("%s[%d].%s", c.name, i, f)
				}
			}

			if field := checkValues(item); field != "" {
				return fmt.Sprintf("%s[%d].%s", c.name, i, field)
			}
		}
	}

	return ""
}

// The values eumaeus accepts for its enumerated fields, and its longest
// free text, in bytes.
var (
	enums = map[string][]string{
		"state":  {"running", "resumable"},
		"status": {"idle", "busy", "waiting"},
	}
	trusts     = []string{"trusted", "not_trusted", "not_applicable"}
	severities = []string{"info", "warn"}
)

const maxText = 512

// checkValues names the first field of one item that eumaeus would refuse
// for its value, or "".
func checkValues(item map[string]any) string {
	for field, allowed := range enums {
		if v, ok := item[field]; ok && !slices.Contains(allowed, fmt.Sprint(v)) {
			return field
		}
	}

	for _, field := range []string{"title", "branch", "reason", "name"} {
		if s, ok := item[field].(string); ok && len(s) > maxText {
			return field
		}
	}

	if trust, ok := item["trust"].(map[string]any); ok {
		for _, v := range trust {
			if !slices.Contains(trusts, fmt.Sprint(v)) {
				return "trust"
			}
		}
	}

	flags, _ := item["flags"].([]any)
	for j, f := range flags {
		flag, _ := f.(map[string]any)
		if !slices.Contains(severities, fmt.Sprint(flag["severity"])) {
			return fmt.Sprintf("flags[%d].severity", j)
		}

		if msg, _ := flag["message"].(string); len(msg) > maxText {
			return fmt.Sprintf("flags[%d].message", j)
		}
	}

	return ""
}

func etag(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)

	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg, field string) {
	writeJSON(w, status, eumaeus.Error{Error: msg, Field: field})
}
