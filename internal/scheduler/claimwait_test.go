package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// hubArchitect decides claims through the hub's real grant tool, granting
// every one, and reads the ruling back from the store as the architect's
// broker does.
type hubArchitect struct{ *fakeArchitect }

func (h hubArchitect) DecideClaim(ctx context.Context, c plan.Claim) (plan.Ruling, error) {
	srv, err := hub.New(h.st, hub.Identity{RunID: h.run, Role: hub.RoleArchitect, Agent: hub.RoleArchitect})
	if err != nil {
		return plan.Ruling{}, err
	}
	res := srv.Call(ctx, "grant", json.RawMessage(fmt.Sprintf(`{"request":%d,"yes":true,"reason":"it needs new endpoints"}`, c.Lease.ID)))
	if res.IsError {
		return plan.Ruling{}, errors.New(res.Text())
	}
	waits, err := h.st.WaitingLeases(ctx, h.run)
	if err != nil {
		return plan.Ruling{}, err
	}
	if i := slices.IndexFunc(waits, func(w store.LeaseWait) bool { return w.Request == c.Lease.ID }); i >= 0 {
		return plan.Ruling{Decision: plan.RulingWaiting, Holder: waits[i].Holder}, nil
	}
	return plan.Ruling{Decision: plan.RulingGranted}, nil
}

// commands is the surface both tickets needed.
const commands = "app.commands"

// claimAs makes key's builder claim commands through the hub, as its agent
// would.
func (r *rig) claimAs(t *testing.T, key string) {
	t.Helper()
	srv, err := hub.New(r.store, hub.Identity{RunID: r.runID, Role: hub.RoleBuilder, Agent: hub.BuilderName(key), Ticket: key})
	if err != nil {
		t.Error(err)
		return
	}
	if res := srv.Call(context.Background(), "claim", json.RawMessage(`{"surface":"`+commands+`","reason":"new endpoints"}`)); res.IsError {
		t.Error(res.Text())
	}
}

func (r *rig) claimState(t *testing.T, key string) string {
	t.Helper()
	leases, err := r.store.ListLeases(context.Background(), r.runID)
	if err != nil {
		t.Fatal(err)
	}
	state := ""
	for _, l := range leases {
		if l.TicketKey == key && l.Surface == commands {
			state = l.State
		}
	}
	return state
}

func (r *rig) waiting(t *testing.T, key string) bool {
	t.Helper()
	waits, err := r.store.WaitingLeases(context.Background(), r.runID)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(waits, func(w store.LeaseWait) bool { return w.Ticket == key })
}

// TestClaimOnAHeldSurfaceWaitsForItsRelease: DEV-121
// and DEV-122 were planned as sharing no surface, but both needed
// app.commands. DEV-122 claimed it first; DEV-121's claim waits, its
// builder ends its turn, and once DEV-122 leaves building afm grants the
// lease and resumes the same session, which finishes without a person.
func TestClaimOnAHeldSurfaceWaitsForItsRelease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-121", "DEV-122")
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: "app.commands", Paths: []string{"internal/app/"}}); err != nil {
		t.Fatal(err)
	}
	// DEV-121's builder reports blocked once told to wait.
	r.builder.scripts["DEV-121"] = []turn{{text: blockedReport}}
	r.builder.onStart = func(key string) {
		if key == "DEV-122" {
			r.claimAs(t, key)
			waitFor(t, "DEV-122's grant", func() bool { return r.claimState(t, key) == store.LeaseGranted })
			// It keeps the surface until DEV-121's claim is kept waiting.
			waitFor(t, "DEV-121's claim to wait", func() bool { return r.waiting(t, "DEV-121") })
			return
		}
		waitFor(t, "DEV-122's grant", func() bool { return r.claimState(t, "DEV-122") == store.LeaseGranted })
		r.claimAs(t, key)
		waitFor(t, "DEV-121's claim to wait", func() bool { return r.waiting(t, key) })
	}
	a := &fakeArchitect{}
	s := r.brokered(t, 2, a)
	s.d.Architect = hubArchitect{a}
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	for _, key := range []string{"DEV-121", "DEV-122"} {
		if got := r.ticket(t, key).State; got != StateDone {
			t.Errorf("%s = %q, want done", key, got)
		}
	}
	if got := r.sandboxes.readied(); !slices.Equal(got, []string{"DEV-122", "DEV-121"}) {
		t.Errorf("sandbox events = %q, want DEV-121 to finish after DEV-122", got)
	}
	if st := a.stallsSeen(); len(st) != 0 {
		t.Errorf("stalls put to the architect = %+v, want none", st)
	}
	if len(r.builder.starts) != 2 || len(r.builder.resumes) != 1 {
		t.Fatalf("starts = %d, resumes = %d; want each built once and DEV-121 resumed once", len(r.builder.starts), len(r.builder.resumes))
	}
	res := r.builder.resumes[0]
	if keyOf(res.Dir) != "DEV-121" || res.SessionID != "sess-DEV-121" ||
		!strings.Contains(res.Prompt, commands) || !strings.Contains(res.Prompt, "granted") {
		t.Errorf("resume = %+v, want DEV-121's own session told its lease is granted", res)
	}
	if got := r.claimState(t, "DEV-121"); got != store.LeaseReleased {
		t.Errorf("DEV-121's lease = %q, want granted and then released as it left building", got)
	}
	if cs := r.tracker.commentsOn("DEV-121"); len(cs) != 0 {
		t.Errorf("comments on DEV-121 = %q, want none: nothing stalled", cs)
	}
}

// A run stopped while a claim waits refuses the claim and sends the
// ticket back to ready with its work kept, for a later run.
func TestStopWhileAClaimWaitsInterruptsTheTicket(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := newRig(t, "DEV-121", "DEV-122")
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: "app.commands", Paths: []string{"internal/app/"}}); err != nil {
		t.Fatal(err)
	}
	r.builder.scripts["DEV-121"] = []turn{{text: blockedReport}}
	stopped := make(chan struct{})
	r.builder.onStart = func(key string) {
		if key == "DEV-122" {
			r.claimAs(t, key)
			<-stopped // DEV-122 never lets go before the run stops
			return
		}
		waitFor(t, "DEV-122's grant", func() bool { return r.claimState(t, "DEV-122") == store.LeaseGranted })
		r.claimAs(t, key)
		waitFor(t, "DEV-121's claim to wait", func() bool { return r.waiting(t, key) })
	}
	a := &fakeArchitect{}
	s := r.brokered(t, 2, a)
	s.d.Architect = hubArchitect{a}
	done := runAsync(ctx, s)
	waitFor(t, "DEV-121's turn to end", func() bool {
		r.builder.mu.Lock()
		defer r.builder.mu.Unlock()
		return len(r.builder.starts) == 2 && r.builder.running == 1
	})
	cancel()
	close(stopped)
	if err := finish(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want cancelled", err)
	}
	if got := r.ticket(t, "DEV-121").State; got != StateInterrupted {
		t.Errorf("DEV-121 = %q, want interrupted", got)
	}
	if got := r.tracker.stateOf("DEV-121"); got != "Todo" {
		t.Errorf("DEV-121 is %q in the tracker, want back in Todo", got)
	}
	if got := r.claimState(t, "DEV-121"); got != store.LeaseRefused {
		t.Errorf("DEV-121's claim = %q, want refused as the run ended", got)
	}
	if r.waiting(t, "DEV-121") {
		t.Error("DEV-121 still shows a waiting claim after the run ended")
	}
}

// A claim refused for any other reason is refused as before: the builder
// reports blocked and the ticket stalls.
func TestRefusedClaimStillStalls(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-121")
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: "app.commands", Paths: []string{"internal/app/"}}); err != nil {
		t.Fatal(err)
	}
	r.builder.scripts["DEV-121"] = []turn{{text: blockedReport}}
	r.builder.onStart = func(key string) {
		r.claimAs(t, key)
		waitFor(t, "the refusal", func() bool { return r.claimState(t, key) == store.LeaseRefused })
	}
	a := &fakeArchitect{refuse: "split the work"}
	if err := finish(t, runAsync(ctx, r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-121").State; got != StateHeld {
		t.Errorf("DEV-121 = %q, want held after its stall", got)
	}
	if len(r.builder.resumes) != 0 {
		t.Errorf("resumes = %d, want none", len(r.builder.resumes))
	}
}
