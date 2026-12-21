package store

import (
	"context"
	"testing"
)

// crossRepoAPI is a two-repo run where DEV-1 in o/api produces api and
// events, DEV-3 in o/web produces ui, and DEV-2 in o/web consumes all three.
func crossRepoAPI(t *testing.T, s *Store) Run {
	t.Helper()
	ctx := context.Background()
	r := twoRepoRun(t, s, RunRunning)
	for _, sf := range []Surface{
		{RunID: r.ID, Repo: "o/api", Name: "api", Contract: "docs/contracts/api.md"},
		{RunID: r.ID, Repo: "o/api", Name: "events"},
		{RunID: r.ID, Repo: "o/web", Name: "ui"},
	} {
		if err := s.SaveSurface(ctx, sf); err != nil {
			t.Fatal(err)
		}
	}
	for key, repo := range map[string]string{"DEV-1": "o/api", "DEV-2": "o/web", "DEV-3": "o/web"} {
		if err := s.SaveTicket(ctx, Ticket{RunID: r.ID, Key: key, Repo: repo, State: "building"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, ts := range []TicketSurface{
		{TicketKey: "DEV-1", Surface: "o/api:api", Relation: RelProduces},
		{TicketKey: "DEV-1", Surface: "o/api:events", Relation: RelProduces},
		{TicketKey: "DEV-3", Surface: "o/web:ui", Relation: RelProduces},
		{TicketKey: "DEV-2", Surface: "api", Relation: RelConsumes},
		{TicketKey: "DEV-2", Surface: "events", Relation: RelConsumes},
		{TicketKey: "DEV-2", Surface: "ui", Relation: RelConsumes},
	} {
		ts.RunID = r.ID
		if err := s.LinkTicketSurface(ctx, ts); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// freezeV1 proposes ref's first version, its text ref and " v1", and
// freezes it.
func freezeV1(t *testing.T, s *Store, runID int64, ref string) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.ProposeContract(ctx, runID, ref, "builder", ref+" v1\n"); err != nil {
		t.Fatal(err)
	}
	if err := s.FreezeContract(ctx, runID, ref, 1); err != nil {
		t.Fatal(err)
	}
}

// A web ticket consuming o/api's API is given the frozen text once it
// freezes; its own repo's frozen contracts are not, nor an unfrozen one.
func TestFrozenFromOtherReposListsOnlyAnotherReposFrozenContracts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := crossRepoAPI(t, s)
	got, err := s.FrozenFromOtherRepos(ctx, r.ID, "DEV-2")
	if err != nil || len(got) != 0 {
		t.Fatalf("FrozenFromOtherRepos before any freeze = %+v, %v; want none", got, err)
	}
	freezeV1(t, s, r.ID, "o/api:api")
	freezeV1(t, s, r.ID, "o/web:ui")
	// o/api:events is proposed and never frozen.
	if _, err := s.ProposeContract(ctx, r.ID, "o/api:events", "builder", "draft\n"); err != nil {
		t.Fatal(err)
	}
	got, err = s.FrozenFromOtherRepos(ctx, r.ID, "DEV-2")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Repo != "o/api" || got[0].Surface != "api" || got[0].Version != 1 || got[0].Body != "o/api:api v1\n" {
		t.Errorf("FrozenFromOtherRepos(DEV-2) = %+v, want o/api:api v1 alone", got)
	}
	if got, err := s.FrozenFromOtherRepos(ctx, r.ID, "DEV-1"); err != nil || len(got) != 0 {
		t.Errorf("FrozenFromOtherRepos(DEV-1) = %+v, %v; want none, it consumes nothing", got, err)
	}
}

func TestSurfaceRepoResolvesARefAsTheStoreDoes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := crossRepoAPI(t, s)
	for ref, want := range map[string]string{"api": "o/api", "o/api:api": "o/api", "ui": "o/web", "nothing": "o/api"} {
		if got, err := s.SurfaceRepo(ctx, r.ID, ref); err != nil || got != want {
			t.Errorf("SurfaceRepo(%s) = %q, %v; want %q", ref, got, err, want)
		}
	}
}
