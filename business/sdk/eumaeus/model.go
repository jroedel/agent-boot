package eumaeus

// The contract's schemas (docs/openapi-workbench.yaml, components.schemas),
// as Go. Fields agent-boot never reads are left out of the answers it
// decodes; everything it sends is here in full.

import (
	"fmt"
	"log/slog"
	"time"
)

// Error is eumaeus's error body.
type Error struct {
	Error string `json:"error"`
	Field string `json:"field,omitempty"`
}

// ClaimRequest trades an enrollment code for a token.
type ClaimRequest struct {
	Code             string `json:"code"`
	AgentBootVersion string `json:"agent_boot_version,omitempty"`
}

// ClaimResponse is the token, shown once.
type ClaimResponse struct {
	Machine      MachineRef `json:"machine"`
	MachineToken string     `json:"machine_token"`
}

// MachineRef names a machine.
type MachineRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// MachineState is the heartbeat's answer.
type MachineState struct {
	Machine         MachineRef `json:"machine"`
	PendingRequests int        `json:"pending_requests"`

	// InventoryReceivedAt is nil when eumaeus has never had an inventory
	// from this machine, which is eumaeus asking for one.
	InventoryReceivedAt *time.Time `json:"inventory_received_at"`

	ServerTime time.Time `json:"server_time"`
	API        APIInfo   `json:"api"`
}

// APIInfo is what this deployment of eumaeus serves.
type APIInfo struct {
	Serves []string `json:"serves"`
}

// RequestList is the requests waiting for this machine.
type RequestList struct {
	Requests []Request `json:"requests"`
}

// Kinds of request.
const (
	KindLaunch = "launch"
	KindResume = "resume"
	KindStop   = "stop"
)

// Request is something the owner asked this machine to do. Everything in it
// is checked again on the machine (docs/07).
type Request struct {
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	Driver         string    `json:"driver"`
	Folder         string    `json:"folder,omitempty"`     // launch
	SessionID      string    `json:"session_id,omitempty"` // resume, stop
	Name           string    `json:"name,omitempty"`
	PermissionMode string    `json:"permission_mode,omitempty"`
	Companions     []string  `json:"companions,omitzero"`
	TrustFolder    bool      `json:"trust_folder"`
	CreatedAt      time.Time `json:"created_at"`
	ExpiresAt      time.Time `json:"expires_at"`

	// Prompt is the session's first message, in the owner's words. eumaeus
	// sends it only in the answer to the claim, once, and clears it as it
	// records the claim. It is conversation: never logged, never stored.
	Prompt string `json:"prompt,omitempty"`
}

// String describes a request without its prompt, so that a request printed
// by mistake, with %v or %+v, still never prints the prompt.
func (r Request) String() string {
	return fmt.Sprintf("%s request %s (driver %s, folder %q, session %q, with an opening prompt: %t)",
		r.Kind, r.ID, r.Driver, r.Folder, r.SessionID, r.Prompt != "")
}

// LogValue is the request for slog, without its prompt, for the same reason.
func (r Request) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", r.ID), slog.String("kind", r.Kind), slog.String("driver", r.Driver),
		slog.String("folder", r.Folder), slog.String("session", r.SessionID), slog.Bool("prompt", r.Prompt != ""),
	)
}

// Statuses of a result.
const (
	Succeeded = "succeeded"
	Failed    = "failed"
)

// Result is how a claimed request ended.
type Result struct {
	Status  string          `json:"status"`
	Session *StartedSession `json:"session,omitempty"`
	Error   string          `json:"error,omitempty"` // when failed: one sentence a person can act on
	Code    string          `json:"code,omitempty"`  // when the phone can act on the failure
	Flags   []Flag          `json:"flags,omitzero"`
}

// StartedSession is the session a launch or resume brought up.
type StartedSession struct {
	SessionID     string    `json:"session_id"`
	Name          string    `json:"name,omitempty"`
	RemoteControl bool      `json:"remote_control"`
	URL           string    `json:"url,omitempty"`
	StartedAt     time.Time `json:"started_at,omitzero"`
	Attach        string    `json:"attach,omitempty"`
}

// Flag is something worth knowing about a folder before an agent starts in
// it.
type Flag struct {
	Code     string `json:"code"`
	Source   string `json:"source,omitempty"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}
