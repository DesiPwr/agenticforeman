package linear

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const testKey = "lin_api_test_secret"

// call is one GraphQL request the fake received.
type call struct {
	op   string
	vars map[string]any
}

// responder answers one GraphQL operation with a status code and JSON body.
type responder func(vars map[string]any) (int, string)

// fakeLinear is a stand-in for the Linear GraphQL API, answering by
// operation name so a test states only the calls it expects.
type fakeLinear struct {
	t          *testing.T
	responders map[string]responder
	mu         sync.Mutex
	calls      []call
}

var opName = regexp.MustCompile(`^\s*(?:query|mutation)\s+(\w+)`)

func newFake(t *testing.T, responders map[string]responder) (*Client, *fakeLinear) {
	t.Helper()
	f := &fakeLinear{t: t, responders: responders}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return New(srv.URL, testKey, srv.Client()), f
}

func (f *fakeLinear) serve(w http.ResponseWriter, r *http.Request) {
	if got := r.Header.Get("Authorization"); got != testKey {
		f.t.Errorf("Authorization header = %q, want the API key", got)
	}
	if got := r.Header.Get("Content-Type"); got != "application/json" {
		f.t.Errorf("Content-Type = %q, want application/json", got)
	}
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		f.t.Errorf("decode request: %v", err)
		return
	}
	m := opName.FindStringSubmatch(req.Query)
	if m == nil {
		f.t.Errorf("request has no operation name: %q", req.Query)
		return
	}
	f.mu.Lock()
	f.calls = append(f.calls, call{op: m[1], vars: req.Variables})
	f.mu.Unlock()
	resp, ok := f.responders[m[1]]
	if !ok {
		f.t.Errorf("unexpected operation %s", m[1])
		w.WriteHeader(http.StatusTeapot)
		return
	}
	code, body := resp(req.Variables)
	w.WriteHeader(code)
	_, _ = w.Write([]byte(body))
}

func (f *fakeLinear) ops() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = c.op
	}
	return out
}

func ok(body string) responder {
	return func(map[string]any) (int, string) { return http.StatusOK, body }
}

func TestListReady(t *testing.T) {
	page1 := `{"data":{"issues":{
		"nodes":[
			{"id":"u1","identifier":"DEV-1","title":"Low","url":"https://l/DEV-1","description":"## Acceptance criteria\n* a",
			 "priority":4,"prioritySortOrder":0,"number":1,
			 "inverseRelations":{"nodes":[],"pageInfo":{"hasNextPage":false}}},
			{"id":"u2","identifier":"DEV-2","title":"Blocked","url":"https://l/DEV-2","description":"## Acceptance criteria\n* a",
			 "priority":1,"prioritySortOrder":0,"number":2,
			 "inverseRelations":{"nodes":[
				{"type":"blocks","issue":{"identifier":"DEV-8","state":{"type":"started"}}},
				{"type":"related","issue":{"identifier":"DEV-9","state":{"type":"started"}}}
			 ],"pageInfo":{"hasNextPage":false}}}
		],
		"pageInfo":{"hasNextPage":true,"endCursor":"c1"}}}}`
	page2 := `{"data":{"issues":{
		"nodes":[
			{"id":"u3","identifier":"DEV-3","title":"Urgent","url":"https://l/DEV-3","description":"## Acceptance criteria\n* a",
			 "priority":1,"prioritySortOrder":0,"number":3,
			 "inverseRelations":{"nodes":[
				{"type":"blocks","issue":{"identifier":"DEV-7","state":{"type":"completed"}}}
			 ],"pageInfo":{"hasNextPage":false}}},
			{"id":"u4","identifier":"DEV-4","title":"No criteria","url":"https://l/DEV-4","description":null,
			 "priority":2,"prioritySortOrder":0,"number":4,
			 "inverseRelations":{"nodes":[],"pageInfo":{"hasNextPage":false}}}
		],
		"pageInfo":{"hasNextPage":false,"endCursor":"c2"}}}}`

	c, f := newFake(t, map[string]responder{"ReadyIssues": readyPages(t, page1, page2)})

	got, err := c.ListReady(context.Background(), tracker.Query{Team: "DEV", Project: "AgenticForeman 0.1", State: "Todo"})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if ops := f.ops(); len(ops) != 2 {
		t.Errorf("made %d requests, want 2 (one per page): %v", len(ops), ops)
	}
	if keys := keysOf(got.Ready); !slices.Equal(keys, []string{"DEV-3", "DEV-1"}) {
		t.Fatalf("Ready = %v, want [DEV-3 DEV-1]", keys)
	}
	if got.Ready[0].ID != "u3" || got.Ready[0].Title != "Urgent" || got.Ready[0].URL != "https://l/DEV-3" {
		t.Errorf("Ready[0] fields not decoded: %+v", got.Ready[0])
	}
	if len(got.Blocked) != 1 || got.Blocked[0].Key != "DEV-2" || !slices.Equal(got.Blocked[0].By, []string{"DEV-8"}) {
		t.Errorf("Blocked = %+v, want DEV-2 blocked by DEV-8 only", got.Blocked)
	}
	if len(got.Held) != 1 || got.Held[0].Key != "DEV-4" || got.Held[0].Reason != tracker.ReasonNoCriteria {
		t.Errorf("Held = %+v, want DEV-4 for missing criteria", got.Held)
	}
}

// readyPages answers ReadyIssues with page1, then page2 when asked for the
// page after cursor c1, checking the filter on each request.
func readyPages(t *testing.T, page1, page2 string) responder {
	return func(vars map[string]any) (int, string) {
		if vars["team"] != "DEV" || vars["project"] != "AgenticForeman 0.1" || vars["state"] != "Todo" {
			t.Errorf("ReadyIssues vars = %v", vars)
		}
		if vars["after"] == "c1" {
			return http.StatusOK, page2
		}
		if vars["after"] != nil {
			t.Errorf("first page sent after = %v, want none", vars["after"])
		}
		return http.StatusOK, page1
	}
}

func TestListReadyRefusesTruncatedBlockers(t *testing.T) {
	c, _ := newFake(t, map[string]responder{
		"ReadyIssues": ok(`{"data":{"issues":{"nodes":[
			{"id":"u1","identifier":"DEV-1","description":"","priority":1,"prioritySortOrder":0,"number":1,
			 "inverseRelations":{"nodes":[],"pageInfo":{"hasNextPage":true}}}
		],"pageInfo":{"hasNextPage":false}}}}`),
	})
	// Judging readiness on a partial blocker list could start a blocked ticket.
	if _, err := c.ListReady(context.Background(), tracker.Query{Team: "DEV", Project: "P", State: "Todo"}); err == nil {
		t.Error("ListReady with a truncated blocker list succeeded, want an error")
	}
}

// a blocker Linear canceled, or in a state the pack names as
// closed without work, never merges, so it holds nobody; one started still
// holds its ticket.
func TestListReadyFreesTicketsWhoseBlockerClosedWithoutWork(t *testing.T) {
	c, _ := newFake(t, map[string]responder{
		"ReadyIssues": ok(`{"data":{"issues":{"nodes":[
			{"id":"u1","identifier":"DEV-1","description":"## Acceptance criteria\n* a","priority":1,"prioritySortOrder":0,"number":1,
			 "inverseRelations":{"nodes":[
				{"type":"blocks","issue":{"identifier":"DEV-7","state":{"type":"canceled","name":"Canceled"}}},
				{"type":"blocks","issue":{"identifier":"DEV-8","state":{"type":"completed","name":"WONT DO"}}},
				{"type":"blocks","issue":{"identifier":"DEV-6","state":{"type":"backlog","name":"WONT DO"}}}
			 ],"pageInfo":{"hasNextPage":false}}},
			{"id":"u2","identifier":"DEV-2","description":"## Acceptance criteria\n* a","priority":1,"prioritySortOrder":0,"number":2,
			 "inverseRelations":{"nodes":[
				{"type":"blocks","issue":{"identifier":"DEV-7","state":{"type":"canceled","name":"Canceled"}}},
				{"type":"blocks","issue":{"identifier":"DEV-9","state":{"type":"started","name":"In Progress"}}}
			 ],"pageInfo":{"hasNextPage":false}}}
		],"pageInfo":{"hasNextPage":false}}}}`),
	})
	c.WithClosed([]string{"WONT DO"})
	got, err := c.ListReady(context.Background(), tracker.Query{Team: "DEV", Project: "P", State: "Todo"})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if keys := keysOf(got.Ready); !slices.Equal(keys, []string{"DEV-1"}) {
		t.Errorf("Ready = %v, want DEV-1", keys)
	}
	if len(got.Blocked) != 1 || got.Blocked[0].Key != "DEV-2" || !slices.Equal(got.Blocked[0].By, []string{"DEV-9"}) {
		t.Errorf("Blocked = %+v, want DEV-2 by DEV-9 alone", got.Blocked)
	}
	// DEV-8 is done, so it merged: only DEV-7 and DEV-6 closed without work.
	if want := map[string][]string{"DEV-1": {"DEV-7", "DEV-6"}, "DEV-2": {"DEV-7"}}; !reflect.DeepEqual(got.Closed, want) {
		t.Errorf("Closed = %v, want %v", got.Closed, want)
	}
}

const statesBody = `{"data":{"issue":{"id":"uuid-23","state":{"name":"Todo"},"team":{"states":{"nodes":[
	{"id":"s-todo","name":"Todo"},{"id":"s-prog","name":"In Progress"},{"id":"s-done","name":"Done"}
]}}}}}`

func TestMoveTo(t *testing.T) {
	c, f := newFake(t, map[string]responder{
		"IssueStates": ok(statesBody),
		"MoveIssue": func(vars map[string]any) (int, string) {
			if vars["id"] != "uuid-23" || vars["stateId"] != "s-prog" {
				t.Errorf("MoveIssue vars = %v, want uuid-23 to s-prog", vars)
			}
			return http.StatusOK, `{"data":{"issueUpdate":{"success":true,"issue":{"state":{"name":"In Progress"}}}}}`
		},
	})

	if err := c.MoveTo(context.Background(), "DEV-23", "In Progress"); err != nil {
		t.Fatalf("MoveTo: %v", err)
	}
	// The move's answer carries the state it left, so no read follows it.
	if ops := f.ops(); !slices.Equal(ops, []string{"IssueStates", "MoveIssue"}) {
		t.Errorf("operations = %v, want look up and move", ops)
	}
}

func TestMoveToAlreadyThere(t *testing.T) {
	c, f := newFake(t, map[string]responder{"IssueStates": ok(statesBody)})
	if err := c.MoveTo(context.Background(), "DEV-23", "Todo"); err != nil {
		t.Fatalf("MoveTo: %v", err)
	}
	if ops := f.ops(); !slices.Equal(ops, []string{"IssueStates"}) {
		t.Errorf("operations = %v, want only the look-up", ops)
	}
}

func TestMoveToFailures(t *testing.T) {
	tests := []struct {
		name       string
		target     string
		responders map[string]responder
		wantErr    string
		wantIs     error
	}{
		{
			name:       "unknown state names the ones that exist",
			target:     "Ready for QA",
			responders: map[string]responder{"IssueStates": ok(statesBody)},
			wantErr:    `no state "Ready for QA" in DEV-23's team (have: Todo, In Progress, Done)`,
		},
		{
			name:   "update reports no success",
			target: "Done",
			responders: map[string]responder{
				"IssueStates": ok(statesBody),
				"MoveIssue":   ok(`{"data":{"issueUpdate":{"success":false}}}`),
			},
			wantErr: "linear reported no success",
		},
		{
			name:   "read back disagrees",
			target: "Done",
			responders: map[string]responder{
				"IssueStates": ok(statesBody),
				"MoveIssue":   ok(`{"data":{"issueUpdate":{"success":true,"issue":{"state":{"name":"In Progress"}}}}}`),
			},
			wantErr: `read back "In Progress", want "Done"`,
			wantIs:  tracker.ErrReadBack,
		},
		{
			name:       "ticket does not exist",
			target:     "Done",
			responders: map[string]responder{"IssueStates": ok(`{"data":{"issue":null}}`)},
			wantErr:    "not found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newFake(t, tt.responders)
			err := c.MoveTo(context.Background(), "DEV-23", tt.target)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tt.wantErr)
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("err = %v, want it to wrap %v", err, tt.wantIs)
			}
		})
	}
}

func TestComment(t *testing.T) {
	c, f := newFake(t, map[string]responder{
		"IssueID": ok(`{"data":{"issue":{"id":"uuid-23"}}}`),
		"CreateComment": func(vars map[string]any) (int, string) {
			if vars["issueId"] != "uuid-23" || vars["body"] != "PR opened" {
				t.Errorf("CreateComment vars = %v", vars)
			}
			return http.StatusOK, `{"data":{"commentCreate":{"success":true,"comment":{"id":"c-1"}}}}`
		},
		"CommentBody": func(vars map[string]any) (int, string) {
			if vars["id"] != "c-1" {
				t.Errorf("CommentBody vars = %v, want the new comment's id", vars)
			}
			return http.StatusOK, `{"data":{"comment":{"body":"PR opened\n","issue":{"identifier":"DEV-23"}}}}`
		},
	})
	if err := c.Comment(context.Background(), "DEV-23", "PR opened"); err != nil {
		t.Fatalf("Comment: %v", err)
	}
	if ops := f.ops(); !slices.Equal(ops, []string{"IssueID", "CreateComment", "CommentBody"}) {
		t.Errorf("operations = %v, want look up, create, read back", ops)
	}
}

func TestCommentFailures(t *testing.T) {
	tests := []struct {
		name       string
		responders map[string]responder
		wantErr    string
	}{
		{
			name:       "ticket does not exist",
			responders: map[string]responder{"IssueID": ok(`{"data":{"issue":null}}`)},
			wantErr:    "not found",
		},
		{
			name: "create reports no success",
			responders: map[string]responder{
				"IssueID":       ok(`{"data":{"issue":{"id":"uuid-23"}}}`),
				"CreateComment": ok(`{"data":{"commentCreate":{"success":false}}}`),
			},
			wantErr: "linear reported no success",
		},
		{
			name: "read back shows another body",
			responders: map[string]responder{
				"IssueID":       ok(`{"data":{"issue":{"id":"uuid-23"}}}`),
				"CreateComment": ok(`{"data":{"commentCreate":{"success":true,"comment":{"id":"c-1"}}}}`),
				"CommentBody":   ok(`{"data":{"comment":{"body":"y","issue":{"identifier":"DEV-23"}}}}`),
			},
			wantErr: "read back does not match",
		},
		{
			name: "read back finds it on another ticket",
			responders: map[string]responder{
				"IssueID":       ok(`{"data":{"issue":{"id":"uuid-23"}}}`),
				"CreateComment": ok(`{"data":{"commentCreate":{"success":true,"comment":{"id":"c-1"}}}}`),
				"CommentBody":   ok(`{"data":{"comment":{"body":"x","issue":{"identifier":"DEV-24"}}}}`),
			},
			wantErr: "read back does not match",
		},
		{
			name: "read back fails",
			responders: map[string]responder{
				"IssueID":       ok(`{"data":{"issue":{"id":"uuid-23"}}}`),
				"CreateComment": ok(`{"data":{"commentCreate":{"success":true,"comment":{"id":"c-1"}}}}`),
				"CommentBody":   ok(`{"errors":[{"message":"boom"}]}`),
			},
			wantErr: "read back: linear: boom",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newFake(t, tt.responders)
			err := c.Comment(context.Background(), "DEV-23", "x")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestRequestFailures(t *testing.T) {
	tests := []struct {
		name    string
		resp    responder
		wantErr string
	}{
		{
			name: "HTTP error status",
			resp: func(map[string]any) (int, string) {
				return http.StatusUnauthorized, `{"errors":[{"message":"bad key"}]}`
			},
			wantErr: "HTTP 401",
		},
		{
			name:    "GraphQL errors with HTTP 200",
			resp:    ok(`{"errors":[{"message":"Field 'x' not found"},{"message":"second"}]}`),
			wantErr: "Field 'x' not found; second",
		},
		{
			name:    "body is not JSON",
			resp:    ok(`<html>`),
			wantErr: "decode response",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newFake(t, map[string]responder{"IssueID": tt.resp})
			err := c.Comment(context.Background(), "DEV-23", "x")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
			}
			if strings.Contains(err.Error(), testKey) {
				t.Errorf("error leaks the API key: %v", err)
			}
		})
	}
}

func TestUnreachableServer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	c := New(srv.URL, testKey, nil)
	if err := c.Comment(context.Background(), "DEV-23", "x"); err == nil {
		t.Error("Comment against a closed server succeeded, want an error")
	}
}

func keysOf(ts []tracker.Ticket) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Key
	}
	return out
}

// entityNotFound is Linear's real answer for an unknown key, captured from
// the live API: HTTP 200 with an error, not a null issue.
const entityNotFound = `{"errors":[{"message":"Entity not found: Issue","path":["issue"],` +
	`"extensions":{"type":"invalid input","code":"INPUT_ERROR","statusCode":400}}],"data":null}`

func TestMissingTicketIsNotFound(t *testing.T) {
	tests := map[string]func(c *Client) error{
		"MoveTo":  func(c *Client) error { return c.MoveTo(context.Background(), "DEV-99999", "Done") },
		"Comment": func(c *Client) error { return c.Comment(context.Background(), "DEV-99999", "x") },
	}
	for name, call := range tests {
		t.Run(name, func(t *testing.T) {
			c, _ := newFake(t, map[string]responder{
				"IssueStates": ok(entityNotFound),
				"IssueID":     ok(entityNotFound),
			})
			if err := call(c); !errors.Is(err, ErrNotFound) {
				t.Errorf("err = %v, want ErrNotFound", err)
			}
		})
	}
}
