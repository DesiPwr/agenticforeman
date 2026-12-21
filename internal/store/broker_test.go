package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func links(t *testing.T, s *Store, runID int64, edges ...TicketSurface) {
	t.Helper()
	for _, ts := range edges {
		ts.RunID = runID
		if err := s.LinkTicketSurface(context.Background(), ts); err != nil {
			t.Fatalf("LinkTicketSurface(%+v): %v", ts, err)
		}
	}
}

// A surface no ticket in the plan produces has no one to write its contract,
// so its consumers build against it as it is on the base branch.
func TestUnfrozenConsumedSkipsSurfacesNoTicketProduces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api", "store.api")
	links(t, s, run.ID,
		TicketSurface{TicketKey: "DEV-1", Surface: "api", Relation: RelProduces},
		TicketSurface{TicketKey: "DEV-50", Surface: "api", Relation: RelConsumes},
		TicketSurface{TicketKey: "DEV-50", Surface: "store.api", Relation: RelConsumes})
	got, err := s.UnfrozenConsumed(ctx, run.ID, "DEV-50")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"api"}) {
		t.Errorf("DEV-50 waits on %v, want only api, which DEV-1 produces", got)
	}
}

func TestPendingAndRefusedContracts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api")
	pending := func() []ContractVersion {
		t.Helper()
		got, err := s.PendingContracts(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := pending(); len(got) != 0 {
		t.Fatalf("pending with nothing proposed = %+v", got)
	}
	if _, err := s.ProposeContract(ctx, run.ID, "api", "builder-DEV-1", "draft one"); err != nil {
		t.Fatal(err)
	}
	if got := pending(); len(got) != 1 || got[0].Version != 1 || got[0].Body != "draft one" {
		t.Fatalf("pending = %+v, want v1", got)
	}

	if err := s.RefuseContract(ctx, run.ID, "api", 1, "no error cases"); err != nil {
		t.Fatal(err)
	}
	if got := pending(); len(got) != 0 {
		t.Errorf("pending after a refusal = %+v, want none", got)
	}
	vs, err := s.ListContractVersions(ctx, run.ID, "api")
	if err != nil {
		t.Fatal(err)
	}
	if vs[0].RefusedReason != "no error cases" || vs[0].RefusedAt.IsZero() {
		t.Errorf("refused v1 = %+v, want its reason and time", vs[0])
	}
	if err := s.FreezeContract(ctx, run.ID, "api", 1); !errors.Is(err, ErrContractRefused) {
		t.Errorf("freezing a refused version = %v, want ErrContractRefused", err)
	}
	checkFrozenIsNotPending(t, s, run.ID, pending)
}

// checkFrozenIsNotPending: after a refused v1, a v2 waits until frozen, and a
// frozen version cannot then be refused.
func checkFrozenIsNotPending(t *testing.T, s *Store, runID int64, pending func() []ContractVersion) {
	t.Helper()
	ctx := context.Background()
	run := Run{ID: runID}
	if _, err := s.ProposeContract(ctx, run.ID, "api", "builder-DEV-1", "draft two"); err != nil {
		t.Fatal(err)
	}
	if got := pending(); len(got) != 1 || got[0].Version != 2 {
		t.Fatalf("pending = %+v, want v2", got)
	}
	if err := s.FreezeContract(ctx, run.ID, "api", 2); err != nil {
		t.Fatal(err)
	}
	if got := pending(); len(got) != 0 {
		t.Errorf("pending after the freeze = %+v, want none", got)
	}
	if err := s.RefuseContract(ctx, run.ID, "api", 2, "too late"); err == nil {
		t.Error("refused a frozen version, want an error")
	}
	if err := s.RefuseContract(ctx, run.ID, "api", 9, "never proposed"); !errors.Is(err, ErrNotFound) {
		t.Errorf("refusing a missing version = %v, want ErrNotFound", err)
	}
}

func TestProducedWithConsumersAndProducersOf(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	if err := s.SaveSurface(ctx, Surface{RunID: run.ID, Name: "api", Paths: []string{"api/**"}, Contract: "docs/contracts/api.md"}); err != nil {
		t.Fatal(err)
	}
	saveSurfaces(t, s, run.ID, "lonely")
	links(t, s, run.ID,
		TicketSurface{TicketKey: "DEV-1", Surface: "api", Relation: RelProduces},
		TicketSurface{TicketKey: "DEV-3", Surface: "api", Relation: RelProduces},
		TicketSurface{TicketKey: "DEV-1", Surface: "lonely", Relation: RelProduces},
		TicketSurface{TicketKey: "DEV-2", Surface: "api", Relation: RelConsumes})

	got, err := s.ProducedWithConsumers(ctx, run.ID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "api" || got[0].Contract != "docs/contracts/api.md" || !slices.Equal(got[0].Paths, []string{"api/**"}) {
		t.Errorf("DEV-1 produces with consumers %+v, want api only", got)
	}
	if got, err := s.ProducedWithConsumers(ctx, run.ID, "DEV-2"); err != nil || len(got) != 0 {
		t.Errorf("consumer DEV-2 produces %+v, %v; want nothing", got, err)
	}
	producers, err := s.ProducersOf(ctx, run.ID, "api")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(producers, []string{"DEV-1", "DEV-3"}) {
		t.Errorf("ProducersOf(api) = %v, want DEV-1 and DEV-3", producers)
	}

	cv, err := s.ProposeContract(ctx, run.ID, "api", "builder-DEV-1", "GET /api")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FreezeContract(ctx, run.ID, "api", cv.Version); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ProducedWithConsumers(ctx, run.ID, "DEV-1"); err != nil || len(got) != 0 {
		t.Errorf("DEV-1 produces with consumers %+v, %v once api is frozen; want nothing", got, err)
	}
}
