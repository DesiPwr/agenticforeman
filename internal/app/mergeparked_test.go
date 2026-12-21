package app

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A green pull request that shares a file only with an earlier ticket that
// stepped out for a person (held, stalled, or waiting on a decision) is not
// held back by it: it goes on in merge order, and the parked ticket is told
// its pull request may need to catch up with the base. Otherwise a ticket
// held for a person keeps drafts out of review for hours over one shared
// file.
func TestAParkedTicketsSharedFileHoldsNobody(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		tk    store.Ticket
		setup func(*testing.T, *hookFixture)
	}{
		{name: "held", tk: store.Ticket{State: scheduler.StateHeld, Waits: "waits on a person", PR: 8}},
		{name: "stalled", tk: store.Ticket{State: scheduler.StateStalled, PR: 8}},
		{name: "waits on a decision", tk: store.Ticket{State: scheduler.StateReview, PR: 8}, setup: fileDecision},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := lineFixture(t, pack.MergeInOrder, nil)
			tt.tk.Key, tt.tk.Branch = "DEV-28", "afm/dev-28"
			setTicket(t, h, tt.tk)
			if tt.setup != nil {
				tt.setup(t, h)
			}
			h.prs.set(func(p *fakePRs) { p.files[10] = []string{"f8.go", "f10.go"} })
			h.poll(t)
			h.poll(t)
			wantLine(t, h.backendFixture, []int{10}, map[string]string{"DEV-32": "ci: waits its turn to merge (1 ahead)"})
			evs, err := h.st.ListKindEvents(context.Background(), h.run.ID, EventLineWentAhead)
			if err != nil {
				t.Fatal(err)
			}
			const want = "DEV-31 (#10) went ahead of it in the merge line while it stepped out, though they change the same file f8.go: " +
				"its pull request #8 may need to catch up with the base when it comes back"
			var said []string
			for _, e := range evs {
				said = append(said, e.Subject+": "+e.Body)
			}
			if !slices.Equal(said, []string{"DEV-28: " + want}) {
				t.Errorf("events %q, want DEV-28 told once: %s", said, want)
			}
		})
	}
}

// A ticket that stepped out but is still on its way (interrupted, building,
// or red) keeps a pull request that shares its file waiting, as before; and
// a parked ticket a later one builds on still holds it, whatever the files.
func TestATicketStillInTheLineHoldsItsSharedFile(t *testing.T) {
	t.Parallel()
	const out = "ci: waits on DEV-28 (#8 open on GitHub), which stepped out of the merge line "
	tests := []struct {
		name string
		tk   store.Ticket
		deps map[string][]string
		want string
	}{
		{name: "interrupted", tk: store.Ticket{State: scheduler.StateInterrupted, PR: 8},
			want: out + "(interrupted): they change the same file f8.go"},
		{name: "building", tk: store.Ticket{State: scheduler.StateBuilding, PR: 8},
			want: out + "(building): they change the same file f8.go"},
		{name: "held, built on", tk: store.Ticket{State: scheduler.StateHeld, Waits: "waits on a person", PR: 8},
			deps: map[string][]string{"DEV-31": {"DEV-28"}}, want: out + "(held: waits on a person): it builds on DEV-28"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := lineFixture(t, pack.MergeInOrder, tt.deps)
			tt.tk.Key, tt.tk.Branch = "DEV-28", "afm/dev-28"
			setTicket(t, h, tt.tk)
			h.prs.set(func(p *fakePRs) { p.files[10] = []string{"f8.go"} })
			h.poll(t)
			wantLine(t, h.backendFixture, []int{11}, map[string]string{"DEV-31": tt.want})
			evs, err := h.st.ListKindEvents(context.Background(), h.run.ID, EventLineWentAhead)
			if err != nil {
				t.Fatal(err)
			}
			if len(evs) != 0 {
				t.Errorf("events %+v, want none: DEV-31 did not go ahead", evs)
			}
		})
	}
}
