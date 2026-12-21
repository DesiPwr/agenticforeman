package store

import (
	"context"
	"errors"
	"testing"
)

func createRunIn(t *testing.T, s *Store, repo string) Run {
	t.Helper()
	r, err := s.CreateRun(context.Background(), Run{Epic: "E", StartedBy: "n", State: "running", Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRunRecordsItsRepo(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	r := createRunIn(t, s, "o/r")
	got, err := s.GetRun(context.Background(), r.ID)
	if err != nil || got.Repo != "o/r" {
		t.Errorf("GetRun = %+v, %v; want repo o/r", got, err)
	}
}

// A parked agent is resumed in a later run under the same CLI session id.
// Each run keeps its own record; saving in one never moves the other's.
func TestSessionResumedInALaterRunKeepsBoth(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	a, b := mustCreateRun(t, s), mustCreateRun(t, s)
	for _, r := range []Run{a, b} {
		if err := s.SaveSession(ctx, Session{ID: "s1", RunID: r.ID, TicketKey: "DEV-1", Role: "builder", Runtime: "claude-cli"}); err != nil {
			t.Fatalf("SaveSession in run %d: %v", r.ID, err)
		}
	}
	for _, r := range []Run{a, b} {
		got, err := s.GetSession(ctx, r.ID, "s1")
		if err != nil || got.RunID != r.ID {
			t.Errorf("GetSession(run %d) = %+v, %v; want its own record", r.ID, got, err)
		}
		list, err := s.ListSessions(ctx, r.ID)
		if err != nil || len(list) != 1 {
			t.Errorf("ListSessions(run %d) = %+v, %v; want one", r.ID, list, err)
		}
	}
}

func TestFreezeNeverGoesBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := mustCreateRun(t, s)
	if err := s.SaveSurface(ctx, Surface{RunID: r.ID, Name: "api"}); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"v1", "v2"} {
		if _, err := s.ProposeContract(ctx, r.ID, "api", "builder", body); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FreezeContract(ctx, r.ID, "api", 2); err != nil {
		t.Fatalf("freeze v2: %v", err)
	}
	if err := s.FreezeContract(ctx, r.ID, "api", 1); !errors.Is(err, ErrStaleFreeze) {
		t.Errorf("freeze v1 after v2: err = %v, want ErrStaleFreeze", err)
	}
	if err := s.FreezeContract(ctx, r.ID, "api", 2); err != nil {
		t.Errorf("freezing the frozen version again: %v, want no error", err)
	}
	got, err := s.FrozenContract(ctx, r.ID, "api")
	if err != nil || got.Version != 2 {
		t.Errorf("FrozenContract = v%d, %v; want v2", got.Version, err)
	}
}

// Decisions and frozen contracts are kept per repo (docs/design.md, Data and
// cleanup): the next epic's architect reads them across runs. Other repos'
// records never show, and per-run reads stay per run.
func TestRepoReadsSpanRunsOfOneRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	a, b, other := createRunIn(t, s, "o/r"), createRunIn(t, s, "o/r"), createRunIn(t, s, "x/y")
	for _, r := range []Run{a, b, other} {
		decideAndFreeze(t, s, r)
	}

	ds, err := s.RepoDecisions(ctx, "o/r")
	if err != nil {
		t.Fatalf("RepoDecisions: %v", err)
	}
	if len(ds) != 2 || ds[0].RunID != a.ID || ds[1].RunID != b.ID {
		t.Errorf("RepoDecisions = %+v, want run %d's then run %d's", ds, a.ID, b.ID)
	}
	cs, err := s.RepoFrozenContracts(ctx, "o/r")
	if err != nil {
		t.Fatalf("RepoFrozenContracts: %v", err)
	}
	if len(cs) != 1 || cs[0].RunID != b.ID || cs[0].Surface != "api" {
		t.Errorf("RepoFrozenContracts = %+v, want api frozen in the newest run %d", cs, b.ID)
	}
	if own, err := s.ListDecisions(ctx, a.ID); err != nil || len(own) != 1 {
		t.Errorf("ListDecisions(run a) = %+v, %v; want only run a's", own, err)
	}
}

// decideAndFreeze records a decision and freezes an api contract in run r.
func decideAndFreeze(t *testing.T, s *Store, r Run) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.RecordDecision(ctx, Decision{RunID: r.ID, Question: "q", Answer: r.Repo, Tickets: []string{"DEV-1"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSurface(ctx, Surface{RunID: r.ID, Name: "api"}); err != nil {
		t.Fatal(err)
	}
	cv, err := s.ProposeContract(ctx, r.ID, "api", "builder", "from run")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FreezeContract(ctx, r.ID, "api", cv.Version); err != nil {
		t.Fatal(err)
	}
}
