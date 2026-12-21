package merge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// joinedAt is a Joined that says each ticket in at joined the run then.
func joinedAt(at map[string]time.Time) Joined {
	return func(_ context.Context, key string) (time.Time, bool) {
		t, ok := at[key]
		return t, ok
	}
}

// A fix for red main joined the run while another ticket was
// building. It consumed internal/store, which that ticket produces, but it was
// branched from main and its CI passed on main's tip, so nothing of the producer
// was in it: it does not wait for it. A ticket planned with
// its producer from the start still waits, as before.
func TestATicketBuiltWithoutItsProducerDoesNotWaitForIt(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		// joined is when DEV-2 joined the run; zero is planned with DEV-1.
		joined time.Time
		set    func(h *fakeHost, tk fakeTickets)
		// skips says DEV-2 merges without DEV-1; else it waits for it.
		skips bool
		// blocker makes DEV-1 block DEV-2 in the tracker, not produce for it.
		blocker bool
	}{
		{name: "planned together: the producer goes first"},
		{name: "joined after the producer started, green on the base's tip", joined: started.Add(time.Hour), skips: true},
		{name: "joined after the producer opened its pull request, green on the base's tip", joined: started.Add(time.Hour),
			set: func(h *fakeHost, tk fakeTickets) {
				tk["DEV-1"] = store.Ticket{Key: "DEV-1", State: "review", PR: 1, StartedAt: started}
				h.pulls[1] = github.Pull{Number: 1, State: github.Open, HeadSHA: "p1"}
				h.behind["p1...c2"] = 3
			}, skips: true},
		{name: "joined before the producer started", joined: started.Add(-time.Hour)},
		{name: "producer's start unknown", joined: started.Add(time.Hour),
			set: func(_ *fakeHost, tk fakeTickets) { tk["DEV-1"] = store.Ticket{Key: "DEV-1", State: "building"} }},
		{name: "its CI ran on an older base", joined: started.Add(time.Hour),
			set: func(h *fakeHost, _ fakeTickets) { h.behind["t1...c2"] = 2 }},
		{name: "its CI is still running", joined: started.Add(time.Hour),
			set: func(h *fakeHost, _ fakeTickets) { h.checks["c2"] = github.Checks{Total: 2, Pending: 1} }},
		{name: "its CI failed", joined: started.Add(time.Hour),
			set: func(h *fakeHost, _ fakeTickets) { h.checks["c2"] = github.Checks{Total: 2, Failing: []string{"test"}} }},
		{name: "its branch holds the producer's code", joined: started.Add(time.Hour),
			set: func(h *fakeHost, tk fakeTickets) {
				tk["DEV-1"] = store.Ticket{Key: "DEV-1", State: "review", PR: 1, StartedAt: started}
				h.pulls[1] = github.Pull{Number: 1, State: github.Open, HeadSHA: "p1"}
			}},
		{name: "a blocker in the tracker", joined: started.Add(time.Hour), blocker: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h, tk, p := world()
			tk["DEV-1"] = store.Ticket{Key: "DEV-1", State: "building", StartedAt: started}
			if tt.set != nil {
				tt.set(h, tk)
			}
			producers := PlanProducers(p)
			if tt.blocker {
				producers = func(string) []Producer { return []Producer{{Key: "DEV-1"}} }
			}
			joined := map[string]time.Time{}
			if !tt.joined.IsZero() {
				joined["DEV-2"] = tt.joined
			}
			res, err := New(h, tk, producers, nil).WithJoined(joinedAt(joined)).Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
			wantSkipOrWait(t, tt.skips, res, err)
		})
	}
}

// wantSkipOrWait checks DEV-2's merge: merged naming DEV-1 as skipped when
// skips, else refused to wait for DEV-1.
func wantSkipOrWait(t *testing.T, skips bool, res Result, err error) {
	t.Helper()
	if !skips {
		var wait *OrderWait
		if !errors.As(err, &wait) || wait.Producer != "DEV-1" {
			t.Fatalf("Merge = %+v, %v; want it to wait for DEV-1", res, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("Merge: %v; DEV-2 was built without DEV-1, so it does not wait for it", err)
	}
	want := "DEV-1 (produces api): DEV-2 joined the run after DEV-1 started building, and its CI passed on main's tip without DEV-1's code"
	if len(res.Skipped) != 1 || res.Skipped[0].Producer != "DEV-1" || res.Skipped[0].String() != want {
		t.Errorf("Skipped = %+v, want one naming DEV-1: %q", res.Skipped, want)
	}
}

// Order names the producers it skipped, so the inbox and Home can say them.
func TestOrderNamesTheProducerItSkipped(t *testing.T) {
	t.Parallel()
	h, tk, p := world()
	started := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	tk["DEV-1"] = store.Ticket{Key: "DEV-1", State: "building", StartedAt: started}
	m := New(h, tk, PlanProducers(p), nil).WithJoined(joinedAt(map[string]time.Time{"DEV-2": started.Add(time.Minute)}))
	skips, err := m.Order(context.Background(), 7, "DEV-2")
	if err != nil {
		t.Fatalf("Order: %v", err)
	}
	if len(skips) != 1 || !strings.Contains(skips[0].Why, "joined the run after DEV-1 started building") {
		t.Errorf("Order skipped %+v, want DEV-1 named with why", skips)
	}
	if err := m.CheckOrder(context.Background(), 7, "DEV-2"); err != nil {
		t.Errorf("CheckOrder: %v, want nil as Order says", err)
	}
}
