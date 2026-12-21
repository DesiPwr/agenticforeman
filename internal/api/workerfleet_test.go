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
)

// fakeFleet records each call and answers with the machine's name.
type fakeFleet struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeFleet) note(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeFleet) row(name string) (WorkerRow, error) {
	if name == "nobody" {
		return WorkerRow{}, fmt.Errorf("machine %q: %w", name, ErrNotFound)
	}
	if name == "gone" {
		return WorkerRow{}, fmt.Errorf("machine gone was removed: %w", ErrConflict)
	}
	return WorkerRow{WorkerMachine: WorkerMachine{Name: name, State: "online"}, Online: true, Work: "takes work"}, nil
}

func (f *fakeFleet) WorkerBoard(context.Context) ([]WorkerRow, error) {
	f.note("board")
	r, _ := f.row("box")
	return []WorkerRow{r}, nil
}

func (f *fakeFleet) WorkerPanel(_ context.Context, name string) (WorkerPanel, error) {
	f.note("panel " + name)
	r, err := f.row(name)
	return WorkerPanel{Row: r}, err
}

func (f *fakeFleet) PauseWorker(_ context.Context, name string, h WorkerHold) (WorkerRow, error) {
	f.note("pause " + name + " by " + h.By + " why " + h.Why)
	return f.row(name)
}

func (f *fakeFleet) DrainWorker(_ context.Context, name string, h WorkerHold) (WorkerRow, error) {
	f.note("drain " + name + " by " + h.By)
	return f.row(name)
}

func (f *fakeFleet) ResumeWorker(_ context.Context, name string, h WorkerHold) (WorkerRow, error) {
	f.note("resume " + name + " by " + h.By)
	return f.row(name)
}

func (f *fakeFleet) RemoveImpact(_ context.Context, name string) (WorkerImpact, error) {
	f.note("impact " + name)
	return WorkerImpact{Name: name, Tickets: []WorkerTicket{{Ticket: "DEV-1", Run: 1, Since: time.Unix(0, 0)}}, Says: "DEV-1 comes back"}, nil
}

func (f *fakeFleet) WorkerTimings(_ context.Context, machine string) (WorkerTimings, error) {
	f.note("timings " + machine)
	return WorkerTimings{Machine: machine, Tickets: []TicketTiming{}, Speed: []RepoSpeed{}}, nil
}

func newFleetServer(t *testing.T, f WorkerFleet) *httptest.Server {
	t.Helper()
	s, err := NewServer(&fakeBackend{}, ServerConfig{Token: testToken, Poll: 5 * time.Millisecond, WorkerFleet: f})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

// The remote resources screens' routes call the fleet, behind
// the token, and GET /workers/{name}/timings is built once it is there.
func TestFleetRoutesCallTheFleet(t *testing.T) {
	t.Parallel()
	f := &fakeFleet{}
	ts := newFleetServer(t, f)
	for _, c := range []struct{ method, path, body, call, says string }{
		{"GET", "/workers/board", "", "board", `"online":true`},
		{"GET", "/workers/box/panel", "", "panel box", `"row":`},
		{"POST", "/workers/box/pause", `{"why":"lunch","by":"ann"}`, "pause box by ann why lunch", `"name":"box"`},
		{"POST", "/workers/box/drain", `{"by":"ann"}`, "drain box by ann", `"state":"online"`},
		{"POST", "/workers/box/resume", `{"by":"ann"}`, "resume box by ann", `"work":"takes work"`},
		{"GET", "/workers/box/impact", "", "impact box", `"says":"DEV-1 comes back"`},
		{"GET", "/workers/timings", "", "timings ", `"tickets":[]`},
		{"GET", "/workers/box/timings", "", "timings box", `"machine":"box"`},
	} {
		got := call(t, ts, c.method, c.path, c.body)
		if got.code != http.StatusOK || !strings.Contains(got.body, c.says) {
			t.Errorf("%s %s = %d %s; want 200 saying %s", c.method, c.path, got.code, got.body, c.says)
		}
		if last := f.calls[len(f.calls)-1]; last != c.call {
			t.Errorf("%s %s called %q; want %q", c.method, c.path, last, c.call)
		}
		if refused := send(t, ts, c.method, c.path, "", c.body); refused.code != http.StatusUnauthorized {
			t.Errorf("%s %s without the token = %d; want 401", c.method, c.path, refused.code)
		}
	}
}

// A miss is 404, a machine in the wrong state 409, and a hold with an
// unknown field 400, each saying why.
func TestFleetRoutesSayWhatWentWrong(t *testing.T) {
	t.Parallel()
	ts := newFleetServer(t, &fakeFleet{})
	for _, c := range []struct {
		path, body string
		code       int
	}{
		{"/workers/nobody/pause", "{}", http.StatusNotFound},
		{"/workers/gone/drain", "{}", http.StatusConflict},
		{"/workers/box/pause", `{"whom":"x"}`, http.StatusBadRequest},
	} {
		got := call(t, ts, "POST", c.path, c.body)
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal([]byte(got.body), &e)
		if got.code != c.code || e.Error == "" {
			t.Errorf("POST %s = %d %s; want %d with why", c.path, got.code, got.body, c.code)
		}
	}
}

// Without a fleet the timings route still answers that the fleet part builds it.
func TestTimingsNotBuiltWithoutAFleet(t *testing.T) {
	t.Parallel()
	ts := newTestServer(t, &fakeBackend{})
	if got := call(t, ts, "GET", "/workers/box/timings", ""); got.code != http.StatusNotImplemented {
		t.Errorf("status = %d; want 501", got.code)
	}
	if got := call(t, ts, "GET", "/workers/board", ""); got.code == http.StatusOK {
		t.Errorf("board without a fleet = %d; want it unserved", got.code)
	}
}
