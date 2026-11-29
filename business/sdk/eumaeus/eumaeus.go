// Package eumaeus is the client for eumaeus's Workbench API,
// /api/workbench/v1 (docs/05-eumaeus-api.md). The contract is eumaeus's own,
// vendored as docs/openapi-workbench.yaml, and the types below are that
// file's schemas, written by hand: a generator would be a dependency, and
// six routes don't need one. A test checks that the routes called here are
// exactly the routes the contract lists.
//
// The package knows the wire and nothing else. It doesn't know what a
// request means, when to ask, or what to do about a failure; that is
// app/domain/requestapp's.
package eumaeus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Path is where the API lives under eumaeus's own address.
const Path = "/api/workbench/v1"

// Routes are the routes this client calls, as the contract writes them.
var Routes = []string{
	"POST /enrollments/claim",
	"GET /machines/me",
	"PUT /machines/me/inventory",
	"GET /machines/me/requests",
	"POST /machines/me/requests/{id}/claim",
	"POST /machines/me/requests/{id}/result",
}

// maxResponse bounds what is read of any answer. The largest is a request
// list, a few hundred bytes per request.
const maxResponse = 1 << 20

// ErrUnauthorized is a 401: the token was refused because the computer was
// retired on eumaeus, or the token is unknown. The contract makes it
// terminal.
var ErrUnauthorized = errors.New("eumaeus refused this machine's token")

// StatusError is any other answer that wasn't a success, with eumaeus's
// one-sentence error.
type StatusError struct {
	Status  int
	Message string // eumaeus's sentence, or the status text when it sent none
	Field   string // the request field it objected to, where there is one
}

func (e StatusError) Error() string {
	msg := fmt.Sprintf("eumaeus answered %d: %s", e.Status, e.Message)
	if e.Field != "" {
		msg += " (" + e.Field + ")"
	}

	return msg
}

// Temporary reports whether asking again later may succeed: a 429 or a 5xx.
// A network error is temporary too, and isn't a StatusError at all.
func (e StatusError) Temporary() bool {
	return e.Status == http.StatusTooManyRequests || e.Status >= 500
}

// Client talks to one eumaeus as one machine.
type Client struct {
	base      string
	token     string
	userAgent string
	http      *http.Client

	mu    sync.Mutex
	etags map[string]string
}

// New makes a client. eumaeusURL is eumaeus's own address, as in the config
// (https://eumaeus.example.org); the API's path is added here. A nil hc gets
// a client with a 30-second timeout, so a hung connection can't stop the
// poll loop.
func New(eumaeusURL, token, userAgent string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}

	return &Client{
		base:      strings.TrimRight(eumaeusURL, "/") + Path,
		token:     token,
		userAgent: userAgent,
		http:      hc,
		etags:     map[string]string{},
	}
}

// Claim trades a one-time enrollment code for this machine's token. It is
// the one call made without a token.
func Claim(ctx context.Context, eumaeusURL, userAgent, code, version string, hc *http.Client) (ClaimResponse, error) {
	c := New(eumaeusURL, "", userAgent, hc)

	var out ClaimResponse
	_, err := c.do(ctx, http.MethodPost, "/enrollments/claim", ClaimRequest{Code: code, AgentBootVersion: version}, &out, false)

	return out, err
}

// Machine is the heartbeat. changed is false on a 304, when nothing but the
// server's clock moved since the last answer; state is then the zero value.
func (c *Client) Machine(ctx context.Context) (state MachineState, changed bool, err error) {
	changed, err = c.do(ctx, http.MethodGet, "/machines/me", nil, &state, true)
	return state, changed, err
}

// PutInventory replaces what eumaeus holds for this machine. inventory is
// already JSON, because the inventory is built, hashed and trimmed to fit
// elsewhere, and re-encoding it here could only change it.
func (c *Client) PutInventory(ctx context.Context, inventory []byte) error {
	_, err := c.do(ctx, http.MethodPut, "/machines/me/inventory", json.RawMessage(inventory), nil, false)
	return err
}

// Requests lists the requests waiting for this machine, oldest first.
// changed is false on a 304: the list is the same as last time.
func (c *Client) Requests(ctx context.Context) (requests []Request, changed bool, err error) {
	var list RequestList

	changed, err = c.do(ctx, http.MethodGet, "/machines/me/requests", nil, &list, true)

	return list.Requests, changed, err
}

// ClaimRequest takes a request. A StatusError of 409 means another claim won
// or it expired, and 404 that it isn't this machine's; either way, drop it.
func (c *Client) ClaimRequest(ctx context.Context, id string) (Request, error) {
	var req Request
	_, err := c.do(ctx, http.MethodPost, "/machines/me/requests/"+url.PathEscape(id)+"/claim", nil, &req, false)

	return req, err
}

// PostResult says how a claimed request ended.
func (c *Client) PostResult(ctx context.Context, id string, result Result) error {
	_, err := c.do(ctx, http.MethodPost, "/machines/me/requests/"+url.PathEscape(id)+"/result", result, nil, false)
	return err
}

// do makes one call. With cache, it sends the last ETag for the path and
// reports a 304 as unchanged; out is filled only on a 200.
func (c *Client) do(ctx context.Context, method, path string, in, out any, cache bool) (changed bool, err error) {
	var body io.Reader

	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return false, err
		}

		body = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return false, err
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)

	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	if cache {
		c.mu.Lock()
		if tag := c.etags[path]; tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		c.mu.Unlock()
	}

	resp, err := c.http.Do(req)
	if err != nil {
		// The URL is in the error, the token never is.
		return false, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return false, err
	}

	switch {
	case resp.StatusCode == http.StatusNotModified && cache:
		return false, nil
	case resp.StatusCode == http.StatusUnauthorized:
		return false, ErrUnauthorized
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		e := StatusError{Status: resp.StatusCode}

		var body Error
		if json.Unmarshal(raw, &body) == nil && body.Error != "" {
			e.Message, e.Field = body.Error, body.Field
		} else {
			e.Message = http.StatusText(resp.StatusCode)
		}

		return false, e
	}

	if out != nil && resp.StatusCode != http.StatusNoContent {
		if err := json.Unmarshal(raw, out); err != nil {
			return false, fmt.Errorf("eumaeus's answer to %s %s isn't what its contract says: %w", method, path, err)
		}
	}

	if cache {
		c.mu.Lock()
		c.etags[path] = resp.Header.Get("ETag")
		c.mu.Unlock()
	}

	return true, nil
}
