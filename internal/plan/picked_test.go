package plan

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A plan of picked tickets keeps what was picked, what was left out and
// why, and each ticket's project, so the run builds exactly those.
func TestPlannerKeepsThePickedTickets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	gitRepo(t, repo)
	rt := &fakeRunner{replies: []string{invoiceSurfaces, classify("produces", "M"), classify("consumes", "S")}}
	left := []HeldTicket{{Key: "BILL-20", Reason: `it is in "In Progress", not "Todo"`}}
	cfg := PlannerConfig{RunID: r.ID, Repo: repo, Picked: []string{"BILL-12", "OPS-3", "BILL-20"}, LeftOut: left}
	pl, err := NewPlanner(newArchitect(t, st, r.ID, rt), st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pl.Plan(ctx, []Ticket{
		{Key: "BILL-12", Title: "Invoice API", Description: "x", Project: "Billing"},
		{Key: "OPS-3", Title: "Show totals", Description: "y", Project: "Ops"},
	})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if !slices.Equal(p.Picked, cfg.Picked) || !slices.Equal(p.LeftOut, left) {
		t.Errorf("picked %v, left out %v; want %v and %v", p.Picked, p.LeftOut, cfg.Picked, left)
	}
	if e, _ := p.Ticket("OPS-3"); e.Project != "Ops" {
		t.Errorf("OPS-3's project = %q, want Ops", e.Project)
	}
	checkPlanSaved(t, st, r.ID, p)
}

func TestFormatShowsPickedTicketsTheirProjectAndThoseLeftOut(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{{Key: "OPS-3", Title: "Show totals", Project: "Ops"}}, nil)
	p.Picked = []string{"OPS-3", "BILL-20"}
	p.LeftOut = []HeldTicket{{Key: "BILL-20", Reason: `it is in "In Progress", not "Todo"`}}
	out := Format(store.Run{ID: 7, Epic: "Billing", Repo: "o/r"}, p, store.Plan{}, nil)
	for _, want := range []string{
		"Picked tickets: OPS-3, BILL-20",
		"Show totals (project Ops)",
		"Left out:", `BILL-20: it is in "In Progress", not "Todo"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
	if plain := Format(store.Run{ID: 7, Epic: "Billing"}, Derive(nil, threeTickets(), nil), store.Plan{}, nil); strings.Contains(plain, "Picked") {
		t.Errorf("a project's plan names picked tickets:\n%s", plain)
	}
}
