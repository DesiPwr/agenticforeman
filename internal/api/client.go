package api

import (
	"bufio"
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
)

// Client calls the API on behalf of the afm command line.
type Client struct {
	base  string
	token string
	http  *http.Client
}

// NewClient returns a client for the server at base, such as
// http://127.0.0.1:7765, sending token on every call. A nil hc means
// http.DefaultClient, which has no timeout, so the event stream can stay
// open; each call is bounded by its context instead.
func NewClient(base, token string, hc *http.Client) (*Client, error) {
	if base == "" {
		return nil, errors.New("api: a server address is required")
	}
	if token == "" {
		return nil, errors.New("api: a token is required")
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	return &Client{base: strings.TrimRight(base, "/"), token: token, http: hc}, nil
}

// StartRun starts a run.
func (c *Client) StartRun(ctx context.Context, o RunOptions) (Run, error) {
	var r Run
	in, err := o.sent()
	if err != nil {
		return Run{}, err
	}
	return r, c.do(ctx, http.MethodPost, "/runs", nil, in, &r)
}

// Plan makes, shows or approves a project's plan. Making one takes as long
// as the architect does; ctx bounds it.
func (c *Client) Plan(ctx context.Context, o PlanOptions) (PlanResult, error) {
	var p PlanResult
	return p, c.do(ctx, http.MethodPost, "/plans", nil, o, &p)
}

// RunStatus returns a run and its tickets.
func (c *Client) RunStatus(ctx context.Context, run RunRef) (Status, error) {
	var s Status
	return s, c.do(ctx, http.MethodGet, "/runs/"+run.String(), nil, nil, &s)
}

// Server says what the server is: its name, version and the other named
// servers that are up.
func (c *Client) Server(ctx context.Context) (ServerInfo, error) {
	var s ServerInfo
	return s, c.do(ctx, http.MethodGet, "/server", nil, nil, &s)
}

// StopRun stops a run cleanly.
func (c *Client) StopRun(ctx context.Context, run RunRef) (Run, error) {
	var r Run
	return r, c.do(ctx, http.MethodPost, "/runs/"+run.String()+"/stop", nil, nil, &r)
}

// Tickets returns a run's tickets.
func (c *Client) Tickets(ctx context.Context, run RunRef) ([]Ticket, error) {
	var ts []Ticket
	return ts, c.do(ctx, http.MethodGet, "/tickets", runQuery(run), nil, &ts)
}

// Ticket returns one of a run's tickets.
func (c *Client) Ticket(ctx context.Context, run RunRef, key string) (Ticket, error) {
	var t Ticket
	return t, c.do(ctx, http.MethodGet, "/tickets/"+url.PathEscape(key), runQuery(run), nil, &t)
}

// TicketTimeline returns a ticket's steps from planning to merge, oldest
// first.
func (c *Client) TicketTimeline(ctx context.Context, run RunRef, key string) ([]TimelineStep, error) {
	var steps []TimelineStep
	return steps, c.do(ctx, http.MethodGet, "/tickets/"+url.PathEscape(key)+"/timeline", runQuery(run), nil, &steps)
}

// Questions returns the questions agents asked in a run.
func (c *Client) Questions(ctx context.Context, run RunRef) ([]Question, error) {
	var qs []Question
	return qs, c.do(ctx, http.MethodGet, "/questions", runQuery(run), nil, &qs)
}

// Inbox returns what needs the operator in a run.
func (c *Client) Inbox(ctx context.Context, run RunRef) ([]InboxItem, error) {
	var items []InboxItem
	return items, c.do(ctx, http.MethodGet, "/inbox", runQuery(run), nil, &items)
}

// RequestApproval asks reviewer to approve a ticket's pull request.
func (c *Client) RequestApproval(ctx context.Context, run RunRef, key, reviewer string) error {
	return c.do(ctx, http.MethodPost, "/tickets/"+url.PathEscape(key)+"/approval-request", runQuery(run),
		approvalRequest{Reviewer: reviewer}, nil)
}

// Merge re-checks a ticket's pull request and merges it.
func (c *Client) Merge(ctx context.Context, run RunRef, key string, o MergeOptions) (MergeResult, error) {
	var res MergeResult
	return res, c.do(ctx, http.MethodPost, "/tickets/"+url.PathEscape(key)+"/merge", runQuery(run), o, &res)
}

// Resume puts a held or stalled ticket back in the queue with a note.
func (c *Client) Resume(ctx context.Context, run RunRef, key string, o ResumeOptions) (ResumeResult, error) {
	var res ResumeResult
	return res, c.do(ctx, http.MethodPost, "/tickets/"+url.PathEscape(key)+"/resume", runQuery(run), o, &res)
}

// Say sends an agent a message from the operator.
func (c *Client) Say(ctx context.Context, run RunRef, agent string, o SayOptions) (Message, error) {
	var m Message
	return m, c.do(ctx, http.MethodPost, "/agents/"+url.PathEscape(agent)+"/messages", runQuery(run), o, &m)
}

// Reply answers message id of a run, sending o's text to whoever wrote it.
func (c *Client) Reply(ctx context.Context, run RunRef, id int64, o SayOptions) (Message, error) {
	var m Message
	return m, c.do(ctx, http.MethodPost, fmt.Sprintf("/messages/%d/reply", id), runQuery(run), o, &m)
}

// Report returns a run's report.
func (c *Client) Report(ctx context.Context, run RunRef) (Report, error) {
	var r Report
	return r, c.do(ctx, http.MethodGet, "/runs/"+run.String()+"/report", nil, nil, &r)
}

// WeekReport returns the summary of the runs that ended in the last seven
// days.
func (c *Client) WeekReport(ctx context.Context) (WeekReport, error) {
	var r WeekReport
	return r, c.do(ctx, http.MethodGet, "/reports/week", nil, nil, &r)
}

// EpicPerformance returns the performance of every run of an epic.
func (c *Client) EpicPerformance(ctx context.Context, epic string) (EpicPerformance, error) {
	var r EpicPerformance
	return r, c.do(ctx, http.MethodGet, "/reports/epic/"+url.PathEscape(epic), nil, nil, &r)
}

// GC cleans up, or on a dry run lists, finished tickets' leftovers.
func (c *Client) GC(ctx context.Context, o GCOptions) (GCResult, error) {
	var r GCResult
	return r, c.do(ctx, http.MethodPost, "/gc", nil, o, &r)
}

// Resources returns a run's latest resource sample.
func (c *Client) Resources(ctx context.Context, run RunRef) (Sample, error) {
	var s Sample
	return s, c.do(ctx, http.MethodGet, "/resources", runQuery(run), nil, &s)
}

// RunResources returns each ticket's peaks and averages over a run.
func (c *Client) RunResources(ctx context.Context, run RunRef) (RunResources, error) {
	var r RunResources
	return r, c.do(ctx, http.MethodGet, "/runs/"+run.String()+"/resources", nil, nil, &r)
}

// SignInLink asks the server for a one-time link that signs a browser in
// as o.By.
func (c *Client) SignInLink(ctx context.Context, o SignInOptions) (SignInLink, error) {
	var l SignInLink
	return l, c.do(ctx, http.MethodPost, "/ui/sign-in-links", nil, o, &l)
}

// Watch follows a run's event stream from after, calling fn with each event,
// until ctx ends (which returns nil) or fn returns an error (which Watch
// returns).
func (c *Client) Watch(ctx context.Context, run RunRef, after int64, fn func(Event) error) error {
	q := runQuery(run)
	q.Set("after", strconv.FormatInt(after, 10))
	return c.watch(ctx, "/events", q, fn)
}

// WatchIntake follows an intake's own event stream from after, as Watch
// does a run's.
func (c *Client) WatchIntake(ctx context.Context, id, after int64, fn func(Event) error) error {
	return c.watch(ctx, fmt.Sprintf("/intake/%d/events", id), url.Values{"after": {strconv.FormatInt(after, 10)}}, fn)
}

func (c *Client) watch(ctx context.Context, path string, q url.Values, fn func(Event) error) error {
	resp, err := c.send(ctx, http.MethodGet, path, q, nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	err = readEvents(resp.Body, fn)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// readEvents calls fn with the data of each event in an event stream. Only
// data lines matter: the event's ID and kind are in its JSON too.
func readEvents(r io.Reader, fn func(Event) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var e Event
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return fmt.Errorf("read event: %w", err)
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("read events: %w", err)
	}
	return errors.New("the server closed the event stream")
}

func runQuery(run RunRef) url.Values {
	return url.Values{"run": {run.String()}}
}

// do sends in as JSON, when given, and decodes the answer into out, when
// given.
func (c *Client) do(ctx context.Context, method, path string, q url.Values, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(b)
	}
	resp, err := c.send(ctx, method, path, q, body)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("%s %s: read answer: %w", method, path, err)
	}
	return nil
}

// send makes one call and returns the response when it is a 200. Any other
// answer becomes an error carrying the server's message.
func (c *Client) send(ctx context.Context, method, path string, q url.Values, body io.Reader) (*http.Response, error) {
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	// G704: the address is the operator's own afm server, given to
	// NewClient; paths are afm's routes with their parts escaped.
	req, err := http.NewRequestWithContext(ctx, method, u, body) //nolint:gosec // G704: see above
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req) //nolint:gosec // G704: the operator's own afm server, as above
	if err != nil {
		return nil, fmt.Errorf("no afm API answered at %s (is afm serve running?): %w", c.base, err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	var e errorResponse
	if err := json.NewDecoder(resp.Body).Decode(&e); err != nil || e.Error == "" {
		e.Error = resp.Status
	}
	if e.Field != "" {
		return nil, fmt.Errorf("%s %s: %w", method, path, &FieldError{Field: e.Field, Reason: e.Reason})
	}
	return nil, &statusError{msg: fmt.Sprintf("%s %s: %s", method, path, e.Error), code: resp.StatusCode}
}

// statusError is a refused call with the server's message. A 404 or 409 is
// ErrNotFound or ErrConflict again, so a caller can tell a missing record or
// a change to send again from any other refusal.
type statusError struct {
	msg  string
	code int
}

func (e *statusError) Error() string { return e.msg }

func (e *statusError) Unwrap() error {
	switch e.code {
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusConflict:
		return ErrConflict
	case http.StatusBadRequest:
		return ErrInvalid
	}
	return nil
}
