package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// buildBackend is a backend that builds on workers, recording each call.
type buildBackend struct {
	fakeBackend
	mu    sync.Mutex
	calls []string
	grant *workerproto.WorkGrant
	err   error
}

func (b *buildBackend) note(what string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, what)
	return b.err
}

func (b *buildBackend) WorkerWork(_ context.Context, name string, r *workerproto.WorkRequest) (*workerproto.WorkGrant, error) {
	return b.grant, b.note("work " + name + " " + strings.Join(r.Connectors, ","))
}

func (b *buildBackend) WorkerEvent(_ context.Context, name string, e *workerproto.EventReport) error {
	return b.note("event " + name + " " + e.Event)
}

func (b *buildBackend) WorkerResult(_ context.Context, name string, r *workerproto.Result) error {
	return b.note("result " + name + " " + r.Outcome)
}

func (b *buildBackend) WorkerHub(_ context.Context, name string, c *workerproto.HubCall) ([]byte, error) {
	if strings.Contains(c.Line, `"method":"notifications/`) {
		return nil, b.note("hub " + name)
	}
	return []byte(`{"jsonrpc":"2.0","id":1,"result":{}}`), b.note("hub " + name)
}

func (b *buildBackend) WorkerHook(_ context.Context, name string, c *workerproto.HookCall) ([]byte, error) {
	if c.Event == "stop" {
		return nil, b.note("hook " + name + " " + c.Event)
	}
	return []byte(`{"hookSpecificOutput":{"permissionDecision":"deny"}}`), b.note("hook " + name + " " + c.Event)
}

func (b *buildBackend) WorkerPush(_ context.Context, name string, p *workerproto.PushRequest) error {
	return b.note("push " + name + " " + p.Branch)
}

func (b *buildBackend) WorkerLeaseEvents(_ context.Context, name, lease string, after int64) ([]Event, error) {
	return []Event{{ID: after + 1, Kind: "check_requested", Subject: "DEV-7"}}, b.note(fmt.Sprintf("events %s %s %d", name, lease, after))
}

func buildServer(t *testing.T, b Backend, auth func(*http.Request, string) error) *httptest.Server {
	t.Helper()
	s, err := NewServer(b, ServerConfig{Token: testToken, Poll: 5 * time.Millisecond, MachineAuth: auth})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

// The routes a worker builds through answer: its work request,
// events, result, hub calls, pushes and its ticket's events.
func TestWorkerBuildRoutes(t *testing.T) {
	t.Parallel()
	b := &buildBackend{}
	ts := buildServer(t, b, nil)
	lease := "L1"
	for _, c := range []struct {
		name, method, path, body string
		code                     int
		has                      string
	}{
		{"no work", "POST", "/workers/ann/work", envelope(t, &workerproto.WorkRequest{Machine: "ann", Slots: 1, Connectors: []string{"pg"}}), 204, ""},
		{"an event", "POST", "/workers/ann/events", envelope(t, &workerproto.EventReport{Lease: lease, Ticket: "DEV-7", Event: "worker_pushed"}), 204, ""},
		{"a result", "POST", "/workers/ann/results", envelope(t, &workerproto.Result{Lease: lease, Ticket: "DEV-7", Outcome: "done"}), 204, ""},
		{"a hub call", "POST", "/workers/ann/hub", envelope(t, &workerproto.HubCall{Lease: lease, Role: "builder", Line: `{"jsonrpc":"2.0","id":1,"method":"ping"}`}), 200, `"result":{}`},
		{"a hub notification", "POST", "/workers/ann/hub", envelope(t, &workerproto.HubCall{Lease: lease, Role: "builder", Line: `{"jsonrpc":"2.0","method":"notifications/initialized"}`}), 204, ""},
		{"a hook that denies", "POST", "/workers/ann/hook", envelope(t, &workerproto.HookCall{Lease: lease, Role: "builder", Event: "pre-tool-use", Input: `{"tool_name":"Edit"}`}), 200, `"deny"`},
		{"a hook that lets it go", "POST", "/workers/ann/hook", envelope(t, &workerproto.HookCall{Lease: lease, Role: "builder", Event: "stop", Input: `{}`}), 204, ""},
		{"a push", "POST", "/workers/ann/push", envelope(t, &workerproto.PushRequest{Lease: lease, Ticket: "DEV-7", Branch: "afm/dev-7"}), 204, ""},
		{"the ticket's events", "GET", "/workers/ann/leases/L1/events?after=4", "", 200, `"id":5`},
		{"another machine's request", "POST", "/workers/ann/work", envelope(t, &workerproto.WorkRequest{Machine: "bob"}), 400, "bob"},
		{"the wrong kind", "POST", "/workers/ann/results", envelope(t, &workerproto.Drop{Machine: "ann"}), 400, "drop"},
		{"not a message", "POST", "/workers/ann/events", `{"lease":"L1"}`, 400, "decode"},
		{"a bad after", "GET", "/workers/ann/leases/L1/events?after=x", "", 400, "after"},
	} {
		got := call(t, ts, c.method, c.path, c.body)
		if got.code != c.code || !strings.Contains(got.body, c.has) {
			t.Errorf("%s: %d %s; want %d with %q", c.name, got.code, got.body, c.code, c.has)
		}
	}
	want := []string{"work ann pg", "event ann worker_pushed", "result ann done", "hub ann", "hub ann",
		"hook ann pre-tool-use", "hook ann stop", "push ann afm/dev-7", "events ann L1 4"}
	if strings.Join(b.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %q; want %q", b.calls, want)
	}

	b.grant = &workerproto.WorkGrant{Lease: "L2", Run: 3, Task: workerproto.TaskBuild, Ticket: workerproto.Ticket{Key: "DEV-7"}}
	got := call(t, ts, "POST", "/workers/ann/work", envelope(t, &workerproto.WorkRequest{Machine: "ann", Slots: 1}))
	m, err := workerproto.Decode([]byte(strings.TrimSpace(got.body)))
	if got.code != 200 || err != nil || m.(*workerproto.WorkGrant).Lease != "L2" {
		t.Errorf("a grant: %d %s (%v); want the grant's envelope", got.code, got.body, err)
	}
}

// A lease the machine does not hold answers 409, and every route is behind
// the API token.
func TestWorkerBuildRoutesRefuse(t *testing.T) {
	t.Parallel()
	b := &buildBackend{err: fmt.Errorf("%w: lease L1 was taken back", ErrConflict)}
	ts := buildServer(t, b, nil)
	got := call(t, ts, "POST", "/workers/ann/push", envelope(t, &workerproto.PushRequest{Lease: "L1"}))
	if got.code != http.StatusConflict || !strings.Contains(got.body, "taken back") {
		t.Errorf("revoked: %d %s; want 409 saying why", got.code, got.body)
	}
	if refused := send(t, ts, "POST", "/workers/ann/work", "", "{}"); refused.code != http.StatusUnauthorized {
		t.Errorf("without the token: %d; want 401", refused.code)
	}
}

// The per-machine check runs on every route before the body is read or a
// lease looked at, so a machine it refuses learns nothing of leases.
func TestMachineAuthComesFirst(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		err  error
		code int
	}{
		{fmt.Errorf("%w: ann's key does not match", ErrUnauthorized), http.StatusUnauthorized},
		{fmt.Errorf("%w: ann was removed", ErrForbidden), http.StatusForbidden},
		{fmt.Errorf("%w: no machine ann", ErrNotFound), http.StatusNotFound},
	} {
		b := &buildBackend{}
		var asked []string
		ts := buildServer(t, b, func(_ *http.Request, machine string) error {
			asked = append(asked, machine)
			return c.err
		})
		for _, p := range []string{"work", "events", "results", "hub", "push"} {
			if got := call(t, ts, "POST", "/workers/ann/"+p, "not even json"); got.code != c.code {
				t.Errorf("%s with %v: %d %s; want %d", p, c.err, got.code, got.body, c.code)
			}
		}
		if got := call(t, ts, "GET", "/workers/ann/leases/L1/events", ""); got.code != c.code {
			t.Errorf("lease events with %v: %d; want %d", c.err, got.code, c.code)
		}
		if len(b.calls) != 0 || len(asked) != 6 {
			t.Errorf("backend calls %v, auth asked %v; want auth alone, six times", b.calls, asked)
		}
	}
}

// A backend that builds on no workers answers that it does not.
func TestWorkerBuildRoutesWithoutWorkers(t *testing.T) {
	t.Parallel()
	ts := buildServer(t, &fakeBackend{}, nil)
	if got := call(t, ts, "POST", "/workers/ann/work", envelope(t, &workerproto.WorkRequest{Machine: "ann"})); got.code != 404 {
		t.Errorf("%d %s; want 404", got.code, got.body)
	}
	var body errorResponse
	got := call(t, ts, "GET", "/workers/ann/leases/L1/events", "")
	if got.code != 404 || json.Unmarshal([]byte(got.body), &body) != nil || !strings.Contains(body.Error, "worker") {
		t.Errorf("%d %s; want 404 saying the server builds on no workers", got.code, got.body)
	}
}
