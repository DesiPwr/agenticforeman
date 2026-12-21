package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

const blockedReport = "Stuck.\n\n```afm-report\n{\"status\": \"blocked\", \"summary\": \"the store has no query for it\"}\n```"

// stallRig is a run of DEV-1 whose builder reports blocked first, put to an
// architect that decides each stall as told, in turn.
func stallRig(t *testing.T, decisions ...string) (*rig, *fakeArchitect) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.builder.scripts["DEV-1"] = []turn{{text: blockedReport}}
	a := &fakeArchitect{stallDecisions: decisions}
	return r, a
}

func stallKinds(t *testing.T, r *rig) []string {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", StallEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	kinds := make([]string, len(evs))
	for i, e := range evs {
		kinds[i] = e.Kind
	}
	return kinds
}

func TestStalledTicketIsRetriedWithANewBuilder(t *testing.T) {
	t.Parallel()
	r, a := stallRig(t, plan.StallRetry)
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	stalls := a.stallsSeen()
	if len(stalls) != 1 {
		t.Fatalf("architect asked about %d stalls, want 1", len(stalls))
	}
	st := stalls[0]
	if st.Ticket.Key != "DEV-1" || st.Ticket.Title != "Title DEV-1" || !strings.Contains(st.Reason, "the store has no query for it") ||
		st.Ref != "refs/afm/recovery/DEV-1/1" || st.Changed != fakeChanged {
		t.Errorf("stall put to the architect = %+v, want its reason, recovery ref and changes", st)
	}
	if len(r.builder.starts) != 2 || len(r.builder.resumes) != 0 {
		t.Fatalf("starts %d, resumes %d; want a second, new builder session", len(r.builder.starts), len(r.builder.resumes))
	}
	brief := r.builder.starts[1].Brief
	for _, want := range []string{"the store has no query for it", "refs/afm/recovery/DEV-1/1"} {
		if !strings.Contains(brief, want) {
			t.Errorf("retry brief lacks %q:\n%s", want, brief)
		}
	}
	if strings.Contains(r.builder.starts[0].Brief, "stalled") {
		t.Errorf("first brief mentions a stall:\n%s", r.builder.starts[0].Brief)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone || tk.Attempts != 2 {
		t.Errorf("ticket = %+v, want done on attempt 2", tk)
	}
	want := []string{EventStalled, EventStallAsked, EventStallRetry}
	if got := stallKinds(t, r); !slices.Equal(got, want) {
		t.Errorf("stall events = %v, want %v", got, want)
	}
}

func TestASecondStallIsHeldWithoutAskingAgain(t *testing.T) {
	t.Parallel()
	r, a := stallRig(t, plan.StallRetry, plan.StallRetry)
	r.builder.scripts["DEV-1"] = []turn{{text: blockedReport}, {text: blockedReport}}
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(a.stallsSeen()); n != 1 {
		t.Errorf("architect asked %d times, want once", n)
	}
	if len(r.builder.starts) != 2 {
		t.Errorf("%d builder sessions, want 2", len(r.builder.starts))
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateHeld || tk.Attempts != 2 {
		t.Errorf("ticket = %+v, want held after attempt 2", tk)
	}
	want := []string{EventStalled, EventStallAsked, EventStallRetry, EventStalled, EventStallHeld}
	if got := stallKinds(t, r); !slices.Equal(got, want) {
		t.Errorf("stall events = %v, want %v", got, want)
	}
	assertHeldComment(t, r, "stalled again after a retry")
}

func TestArchitectSplitsOrHoldsAStalledTicket(t *testing.T) {
	t.Parallel()
	tests := []struct {
		decision, event string
	}{
		{plan.StallSplit, EventStallSplit},
		{plan.StallHold, EventStallHeld},
	}
	for _, tt := range tests {
		t.Run(tt.decision, func(t *testing.T) {
			r, a := stallRig(t, tt.decision)
			if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(r.builder.starts) != 1 {
				t.Errorf("%d builder sessions, want no retry", len(r.builder.starts))
			}
			assertHeld(t, r, EventStalled, EventStallAsked, tt.event)
			assertHeldComment(t, r, "architect says "+tt.decision)
			if state, why := r.stallState(t); state != stallStates[tt.event] || !strings.Contains(why, tt.decision) {
				t.Errorf("stall state = %q (%q), want %q", state, why, stallStates[tt.event])
			}
		})
	}
}

func TestArchitectFailureHoldsTheStalledTicket(t *testing.T) {
	t.Parallel()
	r, a := stallRig(t)
	a.err = errors.New("store gone")
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateHeld {
		t.Errorf("state = %q, want held", tk.State)
	}
	assertHeldComment(t, r, "store gone")
}

func TestStallNoBuilderCanFixIsHeldWithoutTheArchitect(t *testing.T) {
	t.Parallel()
	r, a := stallRig(t, plan.StallRetry)
	r.tracker.moveErr = errors.New("linear: 503")
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(a.stallsSeen()); n != 0 {
		t.Errorf("architect asked %d times, want never", n)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateHeld {
		t.Errorf("state = %q, want held", tk.State)
	}
	want := []string{EventStalled, EventStallHeld}
	if got := stallKinds(t, r); !slices.Equal(got, want) {
		t.Errorf("stall events = %v, want %v", got, want)
	}
	assertHeldComment(t, r, "no builder can fix")
}

func TestUnfixable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("CI fix round 1: builder failed: %w", runtime.ErrAuth), true},
		{fmt.Errorf("review gate: %w", runtime.ErrUsageCap), true},
		{fmt.Errorf("move to In Progress: %w: 503", ErrTracker), true},
		{fmt.Errorf("create sandbox: %w: exit status 1", sandbox.ErrPrepare), true},
		{errors.New("builder reported blocked: stuck"), false},
	}
	for _, tt := range tests {
		if got := unfixable(tt.err); got != tt.want {
			t.Errorf("unfixable(%v) = %v, want %v", tt.err, got, tt.want)
		}
	}
}

func TestStallState(t *testing.T) {
	t.Parallel()
	ev := func(kind string, b stallBody) store.Event {
		body, _ := json.Marshal(b)
		return store.Event{Kind: kind, Body: string(body)}
	}
	tests := []struct {
		name      string
		evs       []store.Event
		state, by string
	}{
		{"none", nil, "", ""},
		{"stalled", []store.Event{ev(EventStalled, stallBody{Reason: "stuck"})}, StallStalled, "stuck"},
		{"asked", []store.Event{ev(EventStalled, stallBody{Reason: "stuck"}), ev(EventStallAsked, stallBody{})}, StallDeciding, "stuck"},
		{"retried", []store.Event{ev(EventStalled, stallBody{Reason: "stuck"}), ev(EventStallRetry, stallBody{Decision: "fresh try"})},
			StallRetried, "fresh try"},
		{"other kinds are skipped", []store.Event{ev(EventStallHeld, stallBody{Decision: "ask Pat"}), {Kind: EventCIPassed}},
			StallHeld, "ask Pat"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if state, by := StallState(tt.evs); state != tt.state || by != tt.by {
				t.Errorf("StallState = %q, %q; want %q, %q", state, by, tt.state, tt.by)
			}
		})
	}
}

func (r *rig) stallState(t *testing.T) (string, string) {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", StallEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	return StallState(evs)
}

// assertHeld checks DEV-1 is held after the stall events want.
func assertHeld(t *testing.T, r *rig, want ...string) {
	t.Helper()
	if tk := r.ticket(t, "DEV-1"); tk.State != StateHeld {
		t.Errorf("state = %q, want held", tk.State)
	}
	if got := stallKinds(t, r); !slices.Equal(got, want) {
		t.Errorf("stall events = %v, want %v", got, want)
	}
}

func assertHeldComment(t *testing.T, r *rig, want string) {
	t.Helper()
	comments := r.tracker.commentsOn("DEV-1")
	if len(comments) == 0 || !strings.Contains(comments[len(comments)-1], "holding this ticket for a person") ||
		!strings.Contains(comments[len(comments)-1], want) {
		t.Errorf("comments = %q, want the last to hold it for a person naming %q", comments, want)
	}
}
