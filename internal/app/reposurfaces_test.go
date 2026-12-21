package app

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// In a run of two repos a ticket's lease and the claim it waits for name
// their surface repo:name, so a person sees which repo's migrations.
func TestBackendTicketNamesTheSurfacesRepoInARunOfSeveral(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.st.SetRunRepos(ctx, f.run.ID, []store.RunRepo{{Repo: "o/r"}, {Repo: "o/web"}}))
	must(f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-28", Repo: "o/web", State: "building"}))
	must(f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-27", Repo: "o/web", State: "building"}))
	must(f.st.SaveSurface(ctx, store.Surface{RunID: f.run.ID, Repo: "o/web", Name: "migrations", Paths: []string{"db/"}}))
	held, err := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "migrations", TicketKey: "DEV-27"})
	must(err)
	must(f.st.SetLeaseState(ctx, f.run.ID, held.ID, store.LeaseGranted, "free"))
	claim, err := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "migrations", TicketKey: "DEV-28"})
	must(err)
	must(f.st.WaitLease(ctx, f.run.ID, claim.ID, "DEV-27", "after DEV-27"))

	tk, err := f.b.Ticket(ctx, api.RunRef(f.run.ID), "DEV-28")
	must(err)
	if tk.ClaimWait == nil || tk.ClaimWait.Surface != "o/web:migrations" {
		t.Errorf("claim_wait = %+v, want surface o/web:migrations", tk.ClaimWait)
	}
	if len(tk.Leases) != 1 || tk.Leases[0].Surface != "o/web:migrations" {
		t.Errorf("leases = %+v, want o/web:migrations", tk.Leases)
	}
}

// In a run of two repos, a lease the plan grants shows on the ticket's
// timeline as a lease on repo:name.
func TestTimelineNamesTheLeasedSurfacesRepoInARunOfSeveral(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.st.SetRunRepos(ctx, f.run.ID, []store.RunRepo{{Repo: "o/r"}, {Repo: "o/web"}}))
	must(f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-28", Repo: "o/web", State: "building"}))
	must(f.st.SaveSurface(ctx, store.Surface{RunID: f.run.ID, Repo: "o/web", Name: "migrations", Paths: []string{"db/"}}))
	must(f.st.LinkTicketSurface(ctx, store.TicketSurface{RunID: f.run.ID, TicketKey: "DEV-28", Surface: "migrations", Relation: store.RelProduces}))
	_, err := f.st.GrantProducedLeases(ctx, f.run.ID, "DEV-28")
	must(err)
	steps, err := f.b.TicketTimeline(ctx, api.RunRef(f.run.ID), "DEV-28")
	must(err)
	var titles []string
	for _, s := range steps {
		if s.Kind == "lease" {
			titles = append(titles, s.Title)
		}
	}
	if len(titles) != 1 || titles[0] != "Lease on o/web:migrations" {
		t.Errorf("lease steps = %v, want [Lease on o/web:migrations]", titles)
	}
}

func TestPlanViewNamesTheSurfacesRepoInAPlanOfSeveral(t *testing.T) {
	t.Parallel()
	surfaces := []plan.Surface{
		{Repo: "o/api", Name: "migrations", Paths: []string{"db/"}, Design: true},
		{Repo: "o/web", Name: "migrations", Paths: []string{"db/"}, Design: true},
	}
	p := plan.Derive(surfaces, []plan.Ticket{
		{Key: "A-1", Repo: "o/api", Produces: []string{"migrations"}},
		{Key: "A-2", Repo: "o/api", Produces: []string{"migrations"}},
		{Key: "W-1", Repo: "o/web", Produces: []string{"migrations"}},
	}, nil)
	v := planView(p, nil)
	if len(v.Surfaces) != 2 || v.Surfaces[0].Name != "o/api:migrations" || v.Surfaces[1].Name != "o/web:migrations" {
		t.Errorf("surfaces = %+v, want o/api:migrations and o/web:migrations", v.Surfaces)
	}
	if len(v.ConflictSets) != 1 || v.ConflictSets[0].Surface != "o/api:migrations" {
		t.Errorf("conflict sets = %+v, want one on o/api:migrations", v.ConflictSets)
	}
}
