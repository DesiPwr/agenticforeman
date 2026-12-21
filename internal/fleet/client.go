package fleet

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// Client is a worker's way to its conductor's watch, over the conductor's
// API: Base is its URL and HTTP the client that signs each request as this
// machine (the worker's credential is the HTTP client's to add, never
// this package's).
type Client struct {
	Base    string
	HTTP    *http.Client
	Machine string
}

// ErrDeclined is the conductor answering a call and declining it, as
// against not being reached: a worker asks again after a drop, never
// after a refusal.
var ErrDeclined = errors.New("the conductor declined")

// CheckIn sends a heartbeat and reads the conductor's answer.
func (c *Client) CheckIn(ctx context.Context, hb workerproto.Heartbeat) (workerproto.CheckInAnswer, error) {
	body, err := c.post(ctx, "heartbeat", &hb, http.StatusOK)
	if err != nil {
		return workerproto.CheckInAnswer{}, err
	}
	m, err := workerproto.Decode(body)
	if err != nil {
		return workerproto.CheckInAnswer{}, fmt.Errorf("read the conductor's answer to a check-in: %w", err)
	}
	ans, ok := m.(*workerproto.CheckInAnswer)
	if !ok {
		return workerproto.CheckInAnswer{}, fmt.Errorf("the conductor answered a check-in with %s", m.Kind())
	}
	return *ans, nil
}

// GoingAway tells the conductor this machine is about to go away.
func (c *Client) GoingAway(ctx context.Context, g workerproto.GoingAway) error {
	_, err := c.post(ctx, "away", &g, http.StatusNoContent)
	return err
}

// SelfTest reports this machine's self-test.
func (c *Client) SelfTest(ctx context.Context, st workerproto.SelfTest) error {
	_, err := c.post(ctx, "selftest", &st, http.StatusNoContent)
	return err
}

// Publish asks whether this machine may push or open a pull request for a
// lease; any answer but yes is an error.
func (c *Client) Publish(ctx context.Context, p workerproto.Publish) error {
	_, err := c.post(ctx, "publish", &p, http.StatusNoContent)
	return err
}

// Work asks for this machine's next ticket: nil when the conductor has
// none for it.
// The request carries an id, made here when it has none, so the link may
// send it again: the desk answers a repeated id with the grant it gave.
func (c *Client) Work(ctx context.Context, req workerproto.WorkRequest) (*workerproto.WorkGrant, error) {
	if req.Request == "" {
		req.Request = rand.Text()
	}
	body, status, err := c.send(ctx, "work", &req)
	switch {
	case err != nil:
		return nil, err
	case status == http.StatusNoContent:
		return nil, nil //nolint:nilnil // no work is not an error
	case status != http.StatusOK:
		return nil, fmt.Errorf("the conductor refused work_request: %d: %s", status, strings.TrimSpace(string(body)))
	}
	m, err := workerproto.Decode(body)
	if err != nil {
		return nil, fmt.Errorf("read the conductor's work grant: %w", err)
	}
	g, ok := m.(*workerproto.WorkGrant)
	if !ok {
		return nil, fmt.Errorf("the conductor answered a work request with %s", m.Kind())
	}
	return g, nil
}

// Event reports a step of a build this machine holds.
func (c *Client) Event(ctx context.Context, e workerproto.EventReport) error {
	_, err := c.post(ctx, "events", &e, http.StatusNoContent)
	return err
}

// Finish sends a build's result; one for a lease taken back is refused.
func (c *Client) Finish(ctx context.Context, r workerproto.Result) error {
	_, err := c.post(ctx, "results", &r, http.StatusNoContent)
	return err
}

// post sends m to the machine's route and returns the answer's body,
// refusing any status but want.
func (c *Client) post(ctx context.Context, route string, m workerproto.Message, want int) ([]byte, error) {
	body, status, err := c.send(ctx, route, m)
	if err != nil {
		return nil, err
	}
	why := strings.TrimSpace(string(body))
	if status >= 400 && status < 500 {
		return nil, fmt.Errorf("%w %s: %d: %s", ErrDeclined, m.Kind(), status, why)
	}
	if status != want {
		// A proxy's or a restarting conductor's 5xx is not its answer.
		return nil, fmt.Errorf("the conductor could not take %s: %d: %s", m.Kind(), status, why)
	}
	return body, nil
}

// replayable are the messages the conductor may be sent twice to no
// effect: a heartbeat's answer and a self-test's are worked out afresh
// from the conductor's record each time. Go's HTTP client sends a request
// carrying an Idempotency-Key again on a new connection when the
// kept-alive one it chose turns out to have died while idle, as one does
// across a dropped link; without it, a POST is not sent again and the
// first check-in after the link returns fails. The link's own
// transport likewise sends again only a request so marked. A
// work request is marked by its own id instead (resendKey).
var replayable = map[workerproto.Kind]bool{
	workerproto.KindHeartbeat: true,
	workerproto.KindSelfTest:  true,
}

// resendKey is the key marking m safe to send again, empty for a message
// that is not: a work request's own id, as the desk answers a repeat of
// it with the grant it gave, or a fresh key for a replayable message.
func resendKey(m workerproto.Message) string {
	if wr, ok := m.(*workerproto.WorkRequest); ok {
		return wr.Request
	}
	if replayable[m.Kind()] {
		return rand.Text()
	}
	return ""
}

// send sends m to the machine's route and returns the answer's body and
// status.
func (c *Client) send(ctx context.Context, route string, m workerproto.Message) ([]byte, int, error) {
	raw, err := workerproto.Encode(m)
	if err != nil {
		return nil, 0, err //nolint:wrapcheck // the error names the message
	}
	u := strings.TrimSuffix(c.Base, "/") + "/workers/" + url.PathEscape(c.Machine) + "/" + route
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
	if err != nil {
		return nil, 0, fmt.Errorf("send %s to the conductor: %w", m.Kind(), err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key := resendKey(m); key != "" {
		req.Header.Set(link.ResendKey, key)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("send %s to the conductor: %w", m.Kind(), err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, 0, fmt.Errorf("read the conductor's answer to %s: %w", m.Kind(), err)
	}
	return body, res.StatusCode, nil
}
