package store

import (
	"context"
	"errors"
	"testing"
)

func TestPlanRoundTripAndApproval(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r, err := s.CreateRun(ctx, Run{Epic: "P", StartedBy: "n", State: RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPlan(ctx, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetPlan before saving: err = %v, want ErrNotFound", err)
	}
	if err := s.SavePlan(ctx, r.ID, `{"v":1}`); err != nil {
		t.Fatalf("SavePlan: %v", err)
	}
	p, err := s.GetPlan(ctx, r.ID)
	if err != nil {
		t.Fatalf("GetPlan: %v", err)
	}
	if p.Body != `{"v":1}` || p.Approved() || !p.CreatedAt.Equal(fixedNow) {
		t.Errorf("plan = %+v, want body saved, not approved", p)
	}

	if err := s.ApprovePlan(ctx, r.ID, "naresh"); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	p, _ = s.GetPlan(ctx, r.ID)
	if !p.Approved() || p.ApprovedBy != "naresh" || !p.ApprovedAt.Equal(fixedNow) {
		t.Errorf("approved plan = %+v", p)
	}

	// A new plan for the run must be approved again.
	if err := s.SavePlan(ctx, r.ID, `{"v":2}`); err != nil {
		t.Fatal(err)
	}
	if p, _ = s.GetPlan(ctx, r.ID); p.Approved() || p.Body != `{"v":2}` {
		t.Errorf("replanned = %+v, want unapproved v2", p)
	}
}

// A ticket joining a running run changes its approved plan, which stays
// approved: the run builds on it, and a continue needs it approved. So does
// classing its overlaps as the run starts.
func TestJoinedOrClassedPlanKeepsItsApproval(t *testing.T) {
	t.Parallel()
	for name, replace := range map[string]func(*Store, context.Context, int64, string) error{
		"joined":  (*Store).JoinedPlan,
		"classed": (*Store).ClassedPlan,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkReplaceKeepsApproval(t, replace)
		})
	}
}

func checkReplaceKeepsApproval(t *testing.T, replace func(*Store, context.Context, int64, string) error) {
	t.Helper()
	ctx := context.Background()
	s, _ := openTest(t)
	r, err := s.CreateRun(ctx, Run{Epic: "P", StartedBy: "n", State: RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := replace(s, ctx, r.ID, `{"v":2}`); !errors.Is(err, ErrNotFound) {
		t.Errorf("with no plan: err = %v, want ErrNotFound", err)
	}
	if err := s.SavePlan(ctx, r.ID, `{"v":1}`); err != nil {
		t.Fatal(err)
	}
	if err := s.ApprovePlan(ctx, r.ID, "naresh"); err != nil {
		t.Fatal(err)
	}
	if err := replace(s, ctx, r.ID, `{"v":2}`); err != nil {
		t.Fatalf("replace: %v", err)
	}
	p, err := s.GetPlan(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Body != `{"v":2}` || p.ApprovedBy != "naresh" {
		t.Errorf("plan = %+v, want the new body, still approved by naresh", p)
	}
}

func TestApprovePlanMissing(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	if err := s.ApprovePlan(context.Background(), 99, "n"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestLatestPlannedRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	if _, err := s.LatestPlannedRun(ctx, "P", "o/r"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no runs: err = %v, want ErrNotFound", err)
	}
	old, _ := s.CreateRun(ctx, Run{Epic: "P", State: RunPlanned, Repo: "o/r"})
	want, _ := s.CreateRun(ctx, Run{Epic: "P", State: RunPlanned, Repo: "o/r"})
	for _, r := range []Run{
		{Epic: "P", State: "running", Repo: "o/r"},
		{Epic: "Other", State: RunPlanned, Repo: "o/r"},
		{Epic: "P", State: RunPlanned, Repo: "o/other"},
	} {
		if _, err := s.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.LatestPlannedRun(ctx, "P", "o/r")
	if err != nil {
		t.Fatalf("LatestPlannedRun: %v", err)
	}
	if got.ID != want.ID || got.ID == old.ID {
		t.Errorf("run = %d, want %d", got.ID, want.ID)
	}
}

func TestLatestShownRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	if _, err := s.LatestShownRun(ctx, "P", "o/r"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no runs: err = %v, want ErrNotFound", err)
	}
	running, _ := s.CreateRun(ctx, Run{Epic: "P", State: RunRunning, Repo: "o/r"})
	for _, r := range []Run{
		{Epic: "P", State: RunStopped, Repo: "o/r"},
		{Epic: "P", State: "finished", Repo: "o/r"},
		{Epic: "Other", State: RunPlanned, Repo: "o/r"},
		{Epic: "P", State: RunPlanned, Repo: "o/other"},
	} {
		if _, err := s.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.LatestShownRun(ctx, "P", "o/r")
	if err != nil {
		t.Fatalf("LatestShownRun: %v", err)
	}
	if got.ID != running.ID {
		t.Errorf("run = %d, want the running run %d", got.ID, running.ID)
	}

	// A newer plan waiting for approval is the one shown.
	planned, _ := s.CreateRun(ctx, Run{Epic: "P", State: RunPlanned, Repo: "o/r"})
	if got, _ = s.LatestShownRun(ctx, "P", "o/r"); got.ID != planned.ID {
		t.Errorf("run = %d, want the newer planned run %d", got.ID, planned.ID)
	}
}

// A later run of the same epic and repository with a plan, in any state,
// is the plan that took an older one's place; another repository's, another
// epic's or one without a plan is not.
func TestLaterPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := func(epic, repo string, withPlan bool) Run {
		t.Helper()
		r, err := s.CreateRun(ctx, Run{Epic: epic, StartedBy: "n", State: RunPlanned, Repo: repo})
		if err != nil {
			t.Fatal(err)
		}
		if withPlan {
			if err := s.SavePlan(ctx, r.ID, "{}"); err != nil {
				t.Fatal(err)
			}
		}
		return r
	}
	old := run("E", "o/r", true)
	run("E", "o/other", true)
	run("F", "o/r", true)
	run("E", "o/r", false)
	if _, err := s.LaterPlan(ctx, old); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LaterPlan with none = %v, want ErrNotFound", err)
	}
	later := run("E", "o/r", true)
	if err := s.SetRunState(ctx, later.ID, RunFinished); err != nil {
		t.Fatal(err)
	}
	got, err := s.LaterPlan(ctx, old)
	if err != nil || got.ID != later.ID {
		t.Fatalf("LaterPlan = %+v, %v; want run %d", got, err, later.ID)
	}
	if _, err := s.LaterPlan(ctx, later); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LaterPlan of the newest = %v, want ErrNotFound", err)
	}
}

// PlansAfter is every later run's plan, whatever its epic, newest first; a
// run with no plan has none.
func TestPlansAfter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	var ids []int64
	for _, epic := range []string{"A", "B", "A", "C"} {
		r, err := s.CreateRun(ctx, Run{Epic: epic, StartedBy: "n", State: RunPlanned, Repo: "o/r"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	for _, id := range []int64{ids[0], ids[1], ids[3]} {
		if err := s.SavePlan(ctx, id, "{}"); err != nil {
			t.Fatal(err)
		}
	}
	ps, err := s.PlansAfter(ctx, ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0].RunID != ids[3] || ps[1].RunID != ids[1] {
		t.Errorf("plans after run %d = %+v; want runs %d and %d", ids[0], ps, ids[3], ids[1])
	}
}
