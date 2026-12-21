package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// Credential gives the Authorization header a worker sends its conductor.
// cli.ConductorCredential is one; it is the only place a worker's
// credential comes from.
type Credential interface {
	Authorization(ctx context.Context) (string, error)
}

// The conductor's refusals a worker acts on.
var (
	// ErrRefused means the conductor refuses this machine: its credential,
	// its approval or its record.
	ErrRefused = errors.New("the conductor refuses this machine")
	// ErrLease means the machine no longer holds the lease it sent under:
	// the conductor took the ticket back. The work on it stops.
	ErrLease = errors.New("the conductor took the lease back")
)

// Client talks to the conductor for one machine. Only work crosses: the
// protocol's messages and the ticket's events, with the credential in the
// Authorization header and nowhere else.
type Client struct {
	base    string
	machine string
	cred    Credential
	http    *http.Client
}

// NewClient is a client of the conductor at base for machine. A nil hc is
// a client with no timeout of its own: a hub call waits as long as the
// check it runs.
func NewClient(base, machine string, cred Credential, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{}
	}
	return &Client{base: strings.TrimRight(base, "/"), machine: machine, cred: cred, http: hc}
}

// Machine is the machine the client speaks for.
func (c *Client) Machine() string { return c.machine }

func (c *Client) path(parts ...string) string {
	return "/workers/" + url.PathEscape(c.machine) + "/" + strings.Join(parts, "/")
}

// do sends body to path and returns the answer's status and body. An
// answer outside 2xx is an error, wrapping ErrRefused or ErrLease when it
// is one of those.
func (c *Client) do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	auth, err := c.cred.Authorization(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("the conductor's credential: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, fmt.Errorf("ask the conductor: %w", err)
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("reach the conductor: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("read the conductor's answer: %w", err)
	}
	if resp.StatusCode/100 == 2 {
		return resp.StatusCode, out, nil
	}
	why := answerError(out)
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return resp.StatusCode, nil, fmt.Errorf("%w (%d): %s", ErrRefused, resp.StatusCode, why)
	case http.StatusConflict:
		return resp.StatusCode, nil, fmt.Errorf("%w: %s", ErrLease, why)
	}
	return resp.StatusCode, nil, fmt.Errorf("the conductor answered %d: %s", resp.StatusCode, why)
}

// answerError is the error an API answer gives, or its body.
func answerError(body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return e.Error
	}
	return strings.TrimSpace(string(body))
}

// post sends m to path.
func (c *Client) post(ctx context.Context, path string, m workerproto.Message) (int, []byte, error) {
	b, err := workerproto.Encode(m)
	if err != nil {
		return 0, nil, err //nolint:wrapcheck // workerproto says which message
	}
	return c.do(ctx, http.MethodPost, path, b)
}

// Work asks for work: a grant, or nil for none now.
func (c *Client) Work(ctx context.Context, r *workerproto.WorkRequest) (*workerproto.WorkGrant, error) {
	code, out, err := c.post(ctx, c.path("work"), r)
	if err != nil || code == http.StatusNoContent {
		return nil, err
	}
	m, err := workerproto.Decode(bytes.TrimSpace(out))
	if err != nil {
		return nil, fmt.Errorf("read the conductor's grant: %w", err)
	}
	g, ok := m.(*workerproto.WorkGrant)
	if !ok {
		return nil, fmt.Errorf("the conductor answered a work request with a %s", m.Kind())
	}
	return g, nil
}

// Event reports one event of a leased ticket.
func (c *Client) Event(ctx context.Context, e *workerproto.EventReport) error {
	_, _, err := c.post(ctx, c.path("events"), e)
	return err
}

// Result reports how a leased ticket ended here.
func (c *Client) Result(ctx context.Context, r *workerproto.Result) error {
	_, _, err := c.post(ctx, c.path("results"), r)
	return err
}

// Push asks whether the machine may push its leased branch.
func (c *Client) Push(ctx context.Context, p *workerproto.PushRequest) error {
	// The route's path in full: only internal/github names git's push.
	_, _, err := c.post(ctx, "/workers/"+url.PathEscape(c.machine)+"/push", p)
	return err
}

// Hub sends one MCP line of the agent of role on the lease's ticket, and
// returns the hub's answer line, nil for a notification.
func (c *Client) Hub(ctx context.Context, lease, role string, line []byte) ([]byte, error) {
	code, out, err := c.post(ctx, c.path("hub"), &workerproto.HubCall{Lease: lease, Role: role, Line: string(line)})
	if err != nil || code == http.StatusNoContent {
		return nil, err
	}
	return bytes.TrimSpace(out), nil
}

// Hook sends one hook of an agent on the machine to the conductor and
// returns its decision, nil when it lets the call go ahead.
func (c *Client) Hook(ctx context.Context, h *workerproto.HookCall) ([]byte, error) {
	code, out, err := c.post(ctx, c.path("hook"), h)
	if err != nil || code == http.StatusNoContent {
		return nil, err
	}
	return bytes.TrimSpace(out), nil
}

// LeaseEvents are the leased ticket's events after id after.
func (c *Client) LeaseEvents(ctx context.Context, lease string, after int64) ([]api.Event, error) {
	_, out, err := c.do(ctx, http.MethodGet, c.path("leases", url.PathEscape(lease), "events")+"?after="+strconv.FormatInt(after, 10), nil)
	if err != nil {
		return nil, err
	}
	var evs []api.Event
	if err := json.Unmarshal(out, &evs); err != nil {
		return nil, fmt.Errorf("read the ticket's events: %w", err)
	}
	return evs, nil
}
