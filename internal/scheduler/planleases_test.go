package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// guarded is what the hub's edit guard and push check said to one builder.
type guarded struct {
	mu       sync.Mutex
	denials  map[string]string          // edited path to the guard's reason, "" when allowed
	unpushed map[string][]hub.Violation // pushed path to the push check's violations
}

// guardEdits makes each builder, as it starts, edit and push one file in
// each of paths through the real hook and push check, as its own ticket.
func (r *rig) guardEdits(t *testing.T, paths ...string) *guarded {
	t.Helper()
	g := &guarded{denials: map[string]string{}, unpushed: map[string][]hub.Violation{}}
	root := t.TempDir()
	r.builder.onStart = func(key string) {
		ctx := context.Background()
		srv, err := hub.New(r.store, hub.Identity{RunID: r.runID, Role: hub.RoleBuilder, Agent: hub.BuilderName(key), Ticket: key})
		if err != nil {
			t.Error(err)
			return
		}
		for _, p := range paths {
			in, _ := json.Marshal(map[string]any{"tool_name": "Edit", "tool_input": map[string]string{"file_path": filepath.Join(root, p)}, "cwd": root})
			var out bytes.Buffer
			if err := srv.Hook(ctx, hub.HookPreToolUse, root, bytes.NewReader(in), &out); err != nil {
				t.Error(err)
			}
			v, err := hub.UnleasedFiles(ctx, r.store, r.runID, key, []string{p})
			if err != nil {
				t.Error(err)
			}
			g.mu.Lock()
			g.denials[p] = out.String()
			g.unpushed[p] = v
			g.mu.Unlock()
		}
	}
	return g
}

func (r *rig) surface(t *testing.T, name string, links map[string]string) {
	t.Helper()
	ctx := context.Background()
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: name, Paths: []string{name + "/"}}); err != nil {
		t.Fatal(err)
	}
	for ticket, rel := range links {
		if err := r.store.LinkTicketSurface(ctx, store.TicketSurface{RunID: r.runID, TicketKey: ticket, Surface: name, Relation: rel}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProducerEditsAndPushesItsSurfaceWithoutClaim(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	r.surface(t, "api", map[string]string{"DEV-1": store.RelProduces})
	r.surface(t, "db", nil) // the plan gives DEV-1 nothing here
	g := r.guardEdits(t, "api/x.go", "db/y.go")
	if err := finish(t, runAsync(ctx, r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if d := g.denials["api/x.go"]; d != "" {
		t.Errorf("edit inside the produced surface was blocked: %s", d)
	}
	if v := g.unpushed["api/x.go"]; len(v) != 0 {
		t.Errorf("push check refused the produced surface: %+v", v)
	}
	if d := g.denials["db/y.go"]; !strings.Contains(d, "deny") {
		t.Errorf("edit inside a surface the plan does not give was allowed: %q", d)
	}
	if v := g.unpushed["db/y.go"]; len(v) != 1 {
		t.Errorf("push check let through a surface the plan does not give: %+v", v)
	}

	leases, err := r.store.ListLeases(ctx, r.runID)
	if err != nil {
		t.Fatal(err)
	}
	if len(leases) != 1 || leases[0].Surface != "api" || leases[0].TicketKey != "DEV-1" || leases[0].State != store.LeaseReleased {
		t.Errorf("leases = %+v, want DEV-1's api lease, released once it left building", leases)
	}
	events, err := r.store.ListSubjectEvents(ctx, r.runID, "api", store.EventLeaseGranted)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || !strings.Contains(events[0].Body, `"DEV-1"`) {
		t.Errorf("grant events = %+v, want one for DEV-1", events)
	}
}

func TestProducerWaitsWhileAnotherHoldsItsSurface(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	// No plan keeps these apart, so the lease check is all that does.
	r.surface(t, "api", map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelProduces})
	r.builder.hold = true
	done := runAsync(ctx, r.scheduler(t, 2))

	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want DEV-1", got)
	}
	passes(t, r, 10)
	select {
	case key := <-r.builder.startedCh:
		t.Fatalf("%s started while DEV-1 held its surface", key)
	default:
	}
	close(r.builder.release)
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s, want DEV-2 once DEV-1 released", got)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %q, want built to done", got)
	}
}

func TestProducerOfASurfaceHeldOutsideTheRunIsHeld(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-2")
	r.surface(t, "db", map[string]string{"DEV-2": store.RelProduces})
	r.grant(t, "db", "DEV-9") // granted through the hub, not building here
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 0 {
		t.Error("a producer started while another ticket held its surface")
	}
	if got := r.ticket(t, "DEV-2").State; got != StateHeld {
		t.Errorf("DEV-2 = %q, want held", got)
	}
}

// grantFails is the real store, except that granting fails.
type grantFails struct{ *store.Store }

func (grantFails) GrantProducedLeasesBeside(context.Context, int64, string, store.Beside) ([]store.Lease, error) {
	return nil, errBroken
}

func TestProducerWhoseGrantFailsDoesNotStart(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.surface(t, "api", map[string]string{"DEV-1": store.RelProduces})
	s := r.scheduler(t, 1)
	s.d.Surfaces = grantFails{r.store}
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 0 {
		t.Error("a producer started with its leases not granted")
	}
}

func TestProducerWhoseGrantFailsIsRecordedHeldWithTheError(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.surface(t, "api", map[string]string{"DEV-1": store.RelProduces})
	s := r.scheduler(t, 1)
	s.d.Surfaces = grantFails{r.store}
	var logs bytes.Buffer
	s.log = slog.New(slog.NewTextHandler(&logs, nil))
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateHeld {
		t.Errorf("DEV-1 = %q, want held", got)
	}
	held := heldLines(logs.String(), "DEV-1")
	if len(held) != 1 || !strings.Contains(held[0], errBroken.Error()) {
		t.Errorf("held log lines = %q, want one carrying the store error", held)
	}
}

// scripted is the real store, except that the consumed contracts and the
// grant answer from a script, one step per call, repeating the last.
type scripted struct {
	*store.Store
	unfrozen [][]string
	grants   []error
}

func (s *scripted) UnfrozenConsumed(context.Context, int64, string) ([]string, error) {
	u := s.unfrozen[0]
	if len(s.unfrozen) > 1 {
		s.unfrozen = s.unfrozen[1:]
	}
	return u, nil
}

func (s *scripted) GrantProducedLeasesBeside(context.Context, int64, string, store.Beside) ([]store.Lease, error) {
	err := s.grants[0]
	if len(s.grants) > 1 {
		s.grants = s.grants[1:]
	}
	return nil, err
}

func TestTicketHeldForANewReasonLogsItOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	taken := fmt.Errorf("api: %w", store.ErrLeaseHeld)
	s.d.Surfaces = &scripted{
		Store:    r.store,
		unfrozen: [][]string{{"api"}, {"api"}, nil},
		grants:   []error{taken, taken, errBroken, errBroken, taken},
	}
	var logs bytes.Buffer
	s.log = slog.New(slog.NewTextHandler(&logs, nil))
	l := newLoop()
	// Two ticks per reason: a contract, a surface, a store error, then the
	// surface again.
	for range 7 {
		if s.contractsFrozen(ctx, l, "DEV-1") {
			s.grantProduced(ctx, l, "DEV-1")
		}
	}

	got := heldLines(logs.String(), "DEV-1")
	want := []string{"waits for a frozen contract", "waits for a surface it produces", errBroken.Error(), "waits for a surface it produces"}
	if len(got) != len(want) {
		t.Fatalf("held log lines = %q, want one for each of %q", got, want)
	}
	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("held line %d = %q, want it to say %q", i, got[i], want[i])
		}
	}
}

// heldLines are the log lines recording the ticket as held.
func heldLines(logs, key string) []string {
	var held []string
	for line := range strings.Lines(logs) {
		if strings.Contains(line, "msg=held") && strings.Contains(line, "ticket="+key) {
			held = append(held, line)
		}
	}
	return held
}
