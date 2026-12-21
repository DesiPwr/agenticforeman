package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestRunStartKeepsHowARunStarted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	if _, err := s.RunStart(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no start kept: err = %v, want ErrNotFound", err)
	}
	if err := s.SetRunStart(ctx, run.ID, `{"project":"A"}`); err != nil {
		t.Fatalf("SetRunStart: %v", err)
	}
	if err := s.SetRunStart(ctx, run.ID, `{"project":"B"}`); err != nil {
		t.Fatalf("SetRunStart again: %v", err)
	}
	got, err := s.RunStart(ctx, run.ID)
	if err != nil || got.Options != `{"project":"B"}` || got.OnServerStart {
		t.Errorf("RunStart = %+v, %v; want the newest options, not marked", got, err)
	}
}

func TestRunsToContinue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	running, _ := s.CreateRun(ctx, Run{Epic: "A", State: RunRunning})
	marked, _ := s.CreateRun(ctx, Run{Epic: "B", State: RunStopped})
	stopped, _ := s.CreateRun(ctx, Run{Epic: "C", State: RunStopped})
	finished, _ := s.CreateRun(ctx, Run{Epic: "D", State: RunFinished})
	for _, r := range []Run{running, marked, stopped, finished} {
		if err := s.SetRunStart(ctx, r.ID, "{}"); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []int64{marked.ID, finished.ID} {
		if err := s.MarkContinueOnStart(ctx, id, true); err != nil {
			t.Fatalf("MarkContinueOnStart: %v", err)
		}
	}
	ids := func() []int64 {
		t.Helper()
		got, err := s.RunsToContinue(ctx)
		if err != nil {
			t.Fatalf("RunsToContinue: %v", err)
		}
		var out []int64
		for _, r := range got {
			out = append(out, r.ID)
		}
		return out
	}
	// A finished run has nothing left to continue, marked or not.
	if got, want := ids(), []int64{running.ID, marked.ID}; !slices.Equal(got, want) {
		t.Errorf("runs to continue = %v, want %v", got, want)
	}
	if err := s.MarkContinueOnStart(ctx, marked.ID, false); err != nil {
		t.Fatal(err)
	}
	if got, want := ids(), []int64{running.ID}; !slices.Equal(got, want) {
		t.Errorf("after unmarking, runs to continue = %v, want %v", got, want)
	}
	if err := s.MarkContinueOnStart(ctx, 999, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("a run with no start kept: err = %v, want ErrNotFound", err)
	}
}

func TestLatestTicketElsewhere(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	old, _ := s.CreateRun(ctx, Run{Epic: "A", State: RunStopped, Repo: "o/api"})
	newer, _ := s.CreateRun(ctx, Run{Epic: "A", State: RunStopped, Repo: "o/api"})
	web, _ := s.CreateRun(ctx, Run{Epic: "A", State: RunStopped, Repo: "o/web"})
	cur, _ := s.CreateRun(ctx, Run{Epic: "A", State: RunRunning, Repo: "o/api"})
	save := func(runID int64, state string, pr int) {
		t.Helper()
		if err := s.SaveTicket(ctx, Ticket{RunID: runID, Key: "DEV-1", State: state, Branch: "afm/dev-1", PR: pr}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.LatestTicketElsewhere(ctx, cur.ID, "DEV-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no other run has it: err = %v, want ErrNotFound", err)
	}
	save(old.ID, "done", 7)
	save(newer.ID, "review", 9)
	save(web.ID, "review", 11) // another repo's ticket of the same key
	save(cur.ID, "queued", 0)
	got, err := s.LatestTicketElsewhere(ctx, cur.ID, "DEV-1")
	if err != nil || got.RunID != newer.ID || got.PR != 9 || got.State != "review" {
		t.Errorf("LatestTicketElsewhere = %+v, %v; want run %d's row with PR 9", got, err, newer.ID)
	}
}

// A blocker built in another repo's run is found there: a run
// in one repo waits on XY-4745, which an earlier run builds in another repo.
func TestLatestTicketInAnotherRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	api, _ := s.CreateRun(ctx, Run{Epic: "A", State: RunRunning, Repo: "o/api"})
	web, _ := s.CreateRun(ctx, Run{Epic: "A", State: RunRunning, Repo: "o/web"})
	if _, err := s.LatestTicketInAnotherRun(ctx, web.ID, "XY-4745"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no run has it: err = %v, want ErrNotFound", err)
	}
	if err := s.SaveTicket(ctx, Ticket{RunID: web.ID, Key: "XY-4745", State: "queued"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LatestTicketInAnotherRun(ctx, web.ID, "XY-4745"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("only this run has it: err = %v, want ErrNotFound", err)
	}
	if err := s.SaveTicket(ctx, Ticket{RunID: api.ID, Key: "XY-4745", State: "review", PR: 12}); err != nil {
		t.Fatal(err)
	}
	got, err := s.LatestTicketInAnotherRun(ctx, web.ID, "XY-4745")
	if err != nil || got.RunID != api.ID || got.PR != 12 {
		t.Errorf("LatestTicketInAnotherRun = %+v, %v; want run %d's row with PR 12", got, err, api.ID)
	}
}
