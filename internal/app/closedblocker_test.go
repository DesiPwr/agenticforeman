package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Planning a ticket whose only blocker is a question closed as
// won't do, a status the pack names as closed without work, places it
// ready, saying the blocker was resolved without merging. A ticket also
// blocked by an open ticket still waits for that one, as before.
func TestPlanFreesATicketWhoseBlockerClosedAsWontDo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p := pack.Pack{
		Tracker: pack.Tracker{Kind: pack.KindFile, Team: "T", Dir: t.TempDir(), Prefix: "T"},
		Statuses: pack.Statuses{Ready: "Todo", Building: "In Progress", Review: "In Review", Done: "Done",
			Closed: []string{"WONT DO"}},
	}
	tr, err := openTracker(p, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	for _, nt := range []tracker.NewTicket{
		{Project: "P", Status: "Todo", Title: "Invoice API", Description: pickedCriteria},
		{Project: "P", Status: "WONT DO", Title: "Q: Which currency?", Description: pickedCriteria},
		{Project: "P", Status: "Todo", Title: "Invoice page", Description: pickedCriteria},
		{Project: "P", Status: "In Progress", Title: "Invoice model", Description: pickedCriteria},
	} {
		if _, err := tr.Create(ctx, nt); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range [][2]string{{"T-2", "T-1"}, {"T-2", "T-3"}, {"T-4", "T-3"}} {
		if err := tr.Link(ctx, l[0], l[1], tracker.LinkBlocks); err != nil {
			t.Fatal(err)
		}
	}
	set, err := tr.ListReady(ctx, tracker.Query{Team: "T", Project: "P", State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	got := plan.Derive(nil, planTickets(set), nil)

	e, ok := got.Ticket("T-1")
	if !ok || !e.Ready() {
		t.Fatalf("T-1 = %+v (planned %v), want ready: its only blocker T-2 is closed as won't do", e, ok)
	}
	waits := got.Waits("T-1")
	if slices.ContainsFunc(waits, func(w string) bool { return strings.Contains(w, "to merge") }) {
		t.Errorf("T-1 waits %q, want no wait for a merge", waits)
	}
	if !slices.ContainsFunc(waits, func(w string) bool {
		return strings.Contains(w, "T-2") && strings.Contains(w, "resolved without merging")
	}) {
		t.Errorf("T-1's plan lines %q do not say T-2 was resolved without merging", waits)
	}
	e, _ = got.Ticket("T-3")
	if e.Ready() || !slices.Equal(e.WaitsForTickets, []string{"T-4"}) {
		t.Errorf("T-3 waits for %q (ready %v), want T-4, still open, alone", e.WaitsForTickets, e.Ready())
	}
}
