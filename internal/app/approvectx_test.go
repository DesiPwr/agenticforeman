package app

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// approvedStarts starts a plan's run as afm run does, the latest planned
// run set running, and a continue as the run it names set running again.
// Each build reports its run on built and runs until stopped, then records
// the run stopped. after, when set, runs once a start is prepared.
type approvedStarts struct {
	st    *store.Store
	built chan int64
	after func()
}

func (s *approvedStarts) start(ctx context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
	id := o.Continue
	if id == 0 {
		r, err := s.st.LatestPlannedRun(ctx, o.Project, o.GitHubRepo)
		if err != nil {
			return store.Run{}, nil, err
		}
		id = r.ID
	}
	if err := s.st.SetRunState(ctx, id, store.RunRunning); err != nil {
		return store.Run{}, nil, err
	}
	r, err := s.st.GetRun(ctx, id)
	if err != nil {
		return store.Run{}, nil, err
	}
	if s.after != nil {
		s.after()
	}
	return r, func(ctx context.Context) error {
		s.built <- r.ID
		<-ctx.Done()
		return errors.Join(ctx.Err(), s.st.SetRunState(context.WithoutCancel(ctx), r.ID, store.RunStopped))
	}, nil
}

// A plan approved by a request that ends while its run starts still keeps
// the run's options, so the run can be continued once it stops.
func TestApprovingAPlanKeepsItsRunsOptionsWhenTheRequestEnds(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	reqCtx, endRequest := context.WithCancel(context.Background())
	defer endRequest()
	s := &approvedStarts{st: f.st, built: make(chan int64, 4), after: endRequest}
	f.b.start = s.start
	r := plannedWith(t, f.st, planRunOptions(t), false)

	if _, err := f.b.ApprovePlan(reqCtx, api.RunRef(r.ID), "ann"); err != nil {
		t.Fatalf("approve with a request that ends: %v", err)
	}
	s.after = nil
	if got := <-s.built; got != r.ID {
		t.Fatalf("run %d built, want %d", got, r.ID)
	}
	ctx := context.Background()
	if _, err := f.st.RunStart(ctx, r.ID); err != nil {
		t.Fatalf("run %d's options were not kept: %v", r.ID, err)
	}
	if _, err := f.b.StopRun(ctx, api.RunRef(r.ID)); err != nil {
		t.Fatal(err)
	}
	waitForStopped(t, f.b, r.ID)
	got, err := f.b.ContinueRun(ctx, api.RunRef(r.ID), api.ContinueOptions{})
	if err != nil {
		t.Fatalf("afm run --continue %d: %v", r.ID, err)
	}
	if got.ID != r.ID || <-s.built != r.ID {
		t.Errorf("continued run %d, want %d building again", got.ID, r.ID)
	}
}

// A run whose options cannot be kept is not started: the approval answers
// with the error, and the plan stays approved for afm run to start.
func TestApprovingAPlanWhoseOptionsCannotBeKeptStartsNothing(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	s := &approvedStarts{st: f.st, built: make(chan int64, 4)}
	f.b.start = s.start
	r := plannedWith(t, f.st, planRunOptions(t), false)
	unbreak := breakRunStarts(t, f.path)

	ctx := context.Background()
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "ann"); err == nil {
		t.Fatal("approving answered no error, though the run's options were not kept")
	}
	f.b.mu.Lock()
	_, live := f.b.active[r.ID]
	f.b.mu.Unlock()
	if live {
		t.Errorf("run %d builds without its options kept", r.ID)
	}
	got, err := f.st.GetRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := f.st.GetPlan(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.RunPlanned || !saved.Approved() {
		t.Fatalf("run %d is %s, plan approved %v; want planned and approved", r.ID, got.State, saved.Approved())
	}

	unbreak()
	started, err := f.b.StartRun(ctx, cli.RunOptions{Project: "Next", GitHubRepo: "o/r", BuilderAllow: planRunOptions(t).BuilderAllow})
	if err != nil {
		t.Fatalf("start the approved plan's run: %v", err)
	}
	if started.ID != r.ID {
		t.Errorf("started run %d, want the approved plan's run %d", started.ID, r.ID)
	}
	if _, err := f.st.RunStart(ctx, r.ID); err != nil {
		t.Errorf("run %d's options were not kept once it started: %v", r.ID, err)
	}
}

// breakRunStarts makes keeping any run's options fail, with a trigger on a
// second connection to the database at path, and returns what removes it.
func breakRunStarts(t *testing.T, path string) func() {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	for _, op := range []string{"INSERT", "UPDATE"} {
		if _, err := db.ExecContext(ctx, `CREATE TRIGGER break_run_start_`+op+` BEFORE `+op+` ON run_starts
			BEGIN SELECT RAISE(ABORT, 'run start broken on purpose'); END`); err != nil {
			t.Fatal(err)
		}
	}
	return func() {
		for _, op := range []string{"INSERT", "UPDATE"} {
			if _, err := db.ExecContext(ctx, `DROP TRIGGER break_run_start_`+op); err != nil {
				t.Fatal(err)
			}
		}
	}
}
