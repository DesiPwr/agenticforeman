package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type continueBackend struct {
	*fakeBackend
	run RunRef
	got ContinueOptions
	err error
}

func (b *continueBackend) ContinueRun(_ context.Context, run RunRef, o ContinueOptions) (Run, error) {
	b.run, b.got = run, o
	if b.err != nil {
		return Run{}, b.err
	}
	return Run{ID: int64(run), State: "running"}, nil
}

func TestContinueRunContinuesTheNamedRun(t *testing.T) {
	b := &continueBackend{fakeBackend: &fakeBackend{}}
	a := call(t, newTestServer(t, b), "POST", "/runs/6/continue", "")
	if a.code != http.StatusOK || b.run != 6 || !strings.Contains(a.body, `"state":"running"`) {
		t.Errorf("POST continue = %d %s (run %d), want run 6 running", a.code, a.body, b.run)
	}
}

func TestContinueRunRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		b    Backend
		code int
	}{
		{"already running", &continueBackend{fakeBackend: &fakeBackend{}, err: fmt.Errorf("run 6 is already running: %w", ErrConflict)}, http.StatusConflict},
		{"server cannot", &fakeBackend{}, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if a := call(t, newTestServer(t, tc.b), "POST", "/runs/6/continue", ""); a.code != tc.code {
				t.Errorf("POST continue = %d %s, want %d", a.code, a.body, tc.code)
			}
		})
	}
}

type addBackend struct {
	*fakeBackend
	run RunRef
	got AddTicketsOptions
}

func (b *addBackend) AddRunTickets(_ context.Context, run RunRef, o AddTicketsOptions) (Run, error) {
	b.run, b.got = run, o
	return Run{ID: int64(run), State: "running"}, nil
}

func TestAddRunTicketsAddsTheNamedTickets(t *testing.T) {
	b := &addBackend{fakeBackend: &fakeBackend{}}
	c, err := NewClient(newTestServer(t, b).URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.AddRunTickets(context.Background(), 6, AddTicketsOptions{Tickets: []string{" OPS-7 "}, By: "naresh"})
	if err != nil || got.ID != 6 || b.run != 6 || len(b.got.Tickets) != 1 || b.got.Tickets[0] != "OPS-7" || b.got.By != "naresh" {
		t.Errorf("AddRunTickets = %+v, %v; backend got run %d %+v", got, err, b.run, b.got)
	}
	for _, body := range []string{`{"tickets": []}`, `{"tickets": ["a b"]}`} {
		if a := call(t, newTestServer(t, b), "POST", "/runs/6/tickets", body); a.code != http.StatusBadRequest {
			t.Errorf("POST tickets %s = %d %s, want 400", body, a.code, a.body)
		}
	}
	if a := call(t, newTestServer(t, &fakeBackend{}), "POST", "/runs/6/tickets", `{"tickets": ["OPS-7"]}`); a.code != http.StatusNotFound {
		t.Errorf("a server that cannot add tickets answered %d", a.code)
	}
}

func TestClientContinueRun(t *testing.T) {
	b := &continueBackend{fakeBackend: &fakeBackend{}}
	c, err := NewClient(newTestServer(t, b).URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.ContinueRun(context.Background(), 6, ContinueOptions{})
	if err != nil || got.ID != 6 || b.run != 6 || b.got != (ContinueOptions{}) {
		t.Errorf("ContinueRun = %+v, %v (run %d, %+v), want run 6 with nothing changed", got, err, b.run, b.got)
	}
	builders, floor, load := 3, 2048, 20.5
	o := ContinueOptions{Builders: &builders, MemoryFloorMB: &floor, LoadCap: &load}
	if _, err := c.ContinueRun(context.Background(), 6, o); err != nil {
		t.Fatal(err)
	}
	if b.got.Builders == nil || *b.got.Builders != 3 || *b.got.MemoryFloorMB != 2048 || *b.got.LoadCap != 20.5 ||
		b.got.MaxSandbox != nil || b.got.CPUIdleFloor != nil {
		t.Errorf("backend got %+v, want builders 3, a 2048 MiB floor and a load cap of 20.5, and nothing else", b.got)
	}
}

// A continue may change the run's capacity; what it leaves out the run
// keeps, and zero is the default as on a new run.
func TestContinueOptionsApply(t *testing.T) {
	o := RunOptions{Builders: 4, MaxSandbox: 4, LoadCap: 14, MemoryFloorMB: 1024}
	zero, sandboxes, idle := 0, 6, 25.0
	got := ContinueOptions{LoadCap: new(float64), MaxSandbox: &sandboxes, CPUIdleFloor: &idle, Builders: &zero}.Apply(o)
	want := RunOptions{Builders: 0, MaxSandbox: 6, LoadCap: 0, MemoryFloorMB: 1024, CPUIdleFloor: 25}
	if got.Builders != want.Builders || got.MaxSandbox != want.MaxSandbox || got.LoadCap != want.LoadCap ||
		got.MemoryFloorMB != want.MemoryFloorMB || got.CPUIdleFloor != want.CPUIdleFloor {
		t.Errorf("Apply = %+v, want %+v", got, want)
	}
}

func TestContinueRefusesBadCapacity(t *testing.T) {
	for _, body := range []string{`{"builders": -1}`, `{"max_sandbox": -1}`, `{"load_cap": -1}`, `{"memory_floor_mb": -1}`,
		`{"cpu_idle_floor": 101}`, `{"colour": "red"}`} {
		b := &continueBackend{fakeBackend: &fakeBackend{}}
		if a := call(t, newTestServer(t, b), "POST", "/runs/6/continue", body); a.code != http.StatusBadRequest || b.run != 0 {
			t.Errorf("POST continue %s = %d %s (backend run %d), want 400 and no continue", body, a.code, a.body, b.run)
		}
	}
}
