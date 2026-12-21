// Package linear is afm's Linear adapter, a tracker.Tracker over Linear's
// GraphQL API: it lists the tickets ready to build, fetches, creates, moves,
// comments on and links tickets, and files questions, reading every write back.
package linear

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Endpoint is Linear's public GraphQL API.
const Endpoint = "https://api.linear.app/graphql"

// ErrNotFound is returned, wrapped, when a ticket key matches no issue. It is
// tracker.ErrNotFound, so callers need not know which tracker answered.
var ErrNotFound = tracker.ErrNotFound

// errNoSuccess is returned when a mutation completes but Linear reports it
// did nothing.
var errNoSuccess = errors.New("linear reported no success")

// Client talks to one Linear workspace with a personal API key.
type Client struct {
	endpoint string
	apiKey   string
	http     *http.Client
	limiter  *Limiter
	// closed are the state names a pack calls closed without work
	//; a state of Linear's canceled type is so already.
	closed []string
}

// WithClosed names the states a ticket is closed in without its work
// done, besides those of Linear's canceled type: a blocker in one holds
// nobody, as it will never merge. It returns c.
func (c *Client) WithClosed(names []string) *Client {
	c.closed = names
	return c
}

// New returns a client for the GraphQL API at endpoint, with a rate limit
// of its own (see WithLimiter). A nil hc gets a client with a 30 second
// timeout.
func New(endpoint, apiKey string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{endpoint: endpoint, apiKey: apiKey, http: hc, limiter: NewLimiter()}
}

// WithLimiter makes c wait on l's rate limit, shared with every client of
// the same API key in the process, and returns c.
func (c *Client) WithLimiter(l *Limiter) *Client {
	c.limiter = l
	return c
}

// Limiter is the rate limit c waits on.
func (c *Client) Limiter() *Limiter { return c.limiter }

type gqlError struct {
	Message string `json:"message"`
}

// maxAnswer is the most of an answer afm reads: far more than any query it
// makes asks for.
const maxAnswer = 32 << 20

// do sends one GraphQL operation and decodes its data into out. A rate
// limit is waited out and the operation sent again, for as long as ctx
// lasts, so it is never the caller's error. Errors never include the API
// key or the request, only the operation's own messages.
func (c *Client) do(ctx context.Context, query string, vars map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	for {
		probe, err := c.limiter.acquire(ctx, c.hasRoom)
		if err != nil {
			return err
		}
		status, answer, header, err := c.send(ctx, body)
		if err == nil && rateLimited(status, answer) {
			c.limiter.release(probe, retryAt(header, time.Now()))
			continue
		}
		c.limiter.release(probe, time.Time{})
		if err != nil {
			return err
		}
		return decode(status, answer, out)
	}
}

// send posts one request and reads its whole answer.
func (c *Client) send(ctx context.Context, body []byte) (int, []byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("call Linear: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("read Linear's answer: %w", err)
	}
	return resp.StatusCode, answer, resp.Header, nil
}

// decode reads an answer that is not a rate limit into out.
func decode(status int, answer []byte, out any) error {
	if status != http.StatusOK {
		snippet := answer[:min(len(answer), 512)]
		return fmt.Errorf("call Linear: HTTP %d: %s", status, bytes.TrimSpace(snippet))
	}
	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []gqlError      `json:"errors"`
	}
	if err := json.Unmarshal(answer, &envelope); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if len(envelope.Errors) > 0 {
		return graphQLError(envelope.Errors)
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("decode response data: %w", err)
	}
	return nil
}

// graphQLError joins Linear's error messages. Linear answers an unknown key
// with HTTP 200 and an "Entity not found" error, which becomes ErrNotFound.
func graphQLError(errs []gqlError) error {
	msgs := make([]string, len(errs))
	notFound := false
	for i, e := range errs {
		msgs[i] = e.Message
		notFound = notFound || strings.HasPrefix(e.Message, "Entity not found")
	}
	joined := strings.Join(msgs, "; ")
	if notFound {
		return fmt.Errorf("linear: %s: %w", joined, ErrNotFound)
	}
	return fmt.Errorf("linear: %s", joined)
}
