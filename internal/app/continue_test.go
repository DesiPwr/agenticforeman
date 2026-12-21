package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// starts records each run start a backend makes. A new run is created
// running; a continued one is the run it names, set running again. Each
// builds until it is stopped.
type starts struct {
	mu   sync.Mutex
	st   *store.Store
	got  []cli.RunOptions
	runs chan int64 // each run as it builds
}

func newStarts(st *store.Store) *starts { return &starts{st: st, runs: make(chan int64, 10)} }

func (s *starts) start(ctx context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
	s.mu.Lock()
	s.got = append(s.got, o)
	s.mu.Unlock()
	var r store.Run
	var err error
	if o.Continue != 0 {
		if err = s.st.SetRunState(ctx, o.Continue, store.RunRunning); err == nil {
			r, err = s.st.GetRun(ctx, o.Continue)
		}
	} else {
		r, err = s.st.CreateRun(ctx, store.Run{Epic: o.Project, StartedBy: "n", State: store.RunRunning, Repo: o.GitHubRepo})
	}
	return r, func(ctx context.Context) error {
		s.runs <- r.ID
		<-ctx.Done()
		return errors.Join(ctx.Err(), s.st.SetRunState(context.WithoutCancel(ctx), r.ID, store.RunStopped))
	}, err
}

func (s *starts) all() []cli.RunOptions {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]cli.RunOptions(nil), s.got...)
}

// startedRun starts a run through b and waits for it to build.
func startedRun(t *testing.T, b *backend, s *starts, project string) int64 {
	t.Helper()
	r, err := b.StartRun(context.Background(), cli.RunOptions{Project: project, GitHubRepo: "o/r", Builders: 3})
	if err != nil {
		t.Fatal(err)
	}
	if got := <-s.runs; got != r.ID {
		t.Fatalf("run %d built, want %d", got, r.ID)
	}
	return r.ID
}

func TestContinueRunStartsAStoppedRunAgainWithItsOwnOptions(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	s := newStarts(f.st)
	f.b.start = s.start
	id := startedRun(t, f.b, s, "Next")
	if _, err := f.b.StopRun(ctx, api.RunRef(id)); err != nil {
		t.Fatal(err)
	}
	waitForStopped(t, f.b, id)
	if !eventually(func() bool { evs, _ := f.st.ListSubjectEvents(ctx, id, "run", api.EventRunEnded); return len(evs) == 1 }) {
		t.Fatal("the stop recorded no end event")
	}
	ended, err := f.st.LastEventID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}

	got, err := f.b.ContinueRun(ctx, api.RunRef(id), api.ContinueOptions{})
	if err != nil {
		t.Fatalf("ContinueRun: %v", err)
	}
	if got.ID != id || <-s.runs != id {
		t.Errorf("continued run %d, want %d building again", got.ID, id)
	}
	if got.FromEvent != ended {
		t.Errorf("continued from event %d, want %d: a follower must read past the earlier end", got.FromEvent, ended)
	}
	all := s.all()
	if len(all) != 2 || all[1].Continue != id || all[1].Project != "Next" || all[1].Builders != 3 {
		t.Errorf("starts = %+v, want the second to continue run %d with the options it started with", all, id)
	}
	if _, err := f.b.ContinueRun(ctx, api.RunRef(id), api.ContinueOptions{}); !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "already running") {
		t.Errorf("continue a running run: %v, want a conflict saying it runs", err)
	}
}

// afm run --continue's capacity flags replace the run's own, and what they
// leave out the run keeps.
func TestContinueRunTakesNewCapacity(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	s := newStarts(f.st)
	f.b.start = s.start
	id := startedRun(t, f.b, s, "Next")
	if _, err := f.b.StopRun(ctx, api.RunRef(id)); err != nil {
		t.Fatal(err)
	}
	waitForStopped(t, f.b, id)
	load, floor := 20.5, 4096
	if _, err := f.b.ContinueRun(ctx, api.RunRef(id), api.ContinueOptions{LoadCap: &load, MemoryFloorMB: &floor}); err != nil {
		t.Fatalf("ContinueRun: %v", err)
	}
	<-s.runs
	all := s.all()
	if len(all) != 2 || all[1].LoadCap != 20.5 || all[1].MemoryFloorMB != 4096 || all[1].Builders != 3 {
		t.Errorf("starts = %+v, want the continue to take the new load cap and floor and keep 3 builders", all)
	}
}

// A run a crash left running is interrupted, recording its end, before it
// continues, so a follower starts past that end too.
func TestContinueRunOfACrashedRunFollowsPastItsInterrupt(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	s := newStarts(f.st)
	f.b.start = s.start
	if err := f.st.SetRunStart(ctx, f.run.ID, `{"Project":"AgenticForeman 0.1","GitHubRepo":"o/r"}`); err != nil {
		t.Fatal(err)
	}
	got, err := f.b.ContinueRun(ctx, api.RunRef(f.run.ID), api.ContinueOptions{})
	if err != nil {
		t.Fatalf("ContinueRun: %v", err)
	}
	evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, "run", api.EventRunEnded)
	if err != nil || len(evs) != 1 {
		t.Fatalf("end events = %+v, %v; want the interrupt's", evs, err)
	}
	if got.FromEvent < evs[0].ID {
		t.Errorf("continued from event %d, before the interrupt's end %d", got.FromEvent, evs[0].ID)
	}
	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-29"); tk.State != store.TicketInterrupted {
		t.Errorf("the crashed run's building ticket = %s, want interrupted to be continued", tk.State)
	}
}

func TestContinueRunRefusesWhatItCannotContinue(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	s := newStarts(f.st)
	f.b.start = s.start
	old, err := f.st.CreateRun(ctx, store.Run{Epic: "Older", StartedBy: "n", State: store.RunStopped, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		run  api.RunRef
		is   error
		want string
	}{
		{"finished", 1, api.ErrConflict, "finished"},
		{"no options kept", api.RunRef(old.ID), api.ErrConflict, "start a new run"},
		{"unknown", 99, api.ErrNotFound, "99"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.b.ContinueRun(ctx, tc.run, api.ContinueOptions{}); !errors.Is(err, tc.is) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("ContinueRun = %v, want %v saying %q", err, tc.is, tc.want)
			}
		})
	}
	if n := len(s.all()); n != 0 {
		t.Errorf("%d runs started, want none", n)
	}
}

// A server that stops, as for an upgrade, continues on its next start every
// run it stopped, and one a crash left running, but not one a person
// stopped.
func TestServerRestartContinuesTheRunsItStopped(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	s := newStarts(f.st)
	f.b.start = s.start
	kept := startedRun(t, f.b, s, "Kept")
	byPerson := startedRun(t, f.b, s, "Stopped")
	if _, err := f.b.StopRun(ctx, api.RunRef(byPerson)); err != nil {
		t.Fatal(err)
	}
	crashed, err := f.st.CreateRun(ctx, store.Run{Epic: "Crashed", StartedBy: "n", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRunStart(ctx, crashed.ID, `{"Project":"Crashed","GitHubRepo":"o/r"}`); err != nil {
		t.Fatal(err)
	}
	f.b.Close() // the server stops

	next := newBackend(f.st, backendConfig{StorePath: f.path, Version: "v0.3.0", Events: f.events.source})
	t.Cleanup(next.Close)
	restarted := newStarts(f.st)
	next.start = restarted.start
	next.continueRuns(ctx)

	var continued []int64
	for _, o := range restarted.all() {
		continued = append(continued, o.Continue)
	}
	if want := []int64{kept, crashed.ID}; !slices.Equal(continued, want) {
		t.Errorf("continued runs %v, want %v: the one the server stopped and the crashed one", continued, want)
	}
	if r, _ := f.st.GetRun(ctx, byPerson); r.State != store.RunStopped {
		t.Errorf("the run a person stopped = %s, want stopped", r.State)
	}
	if r, _ := f.st.GetRun(ctx, f.run.ID); r.State != store.RunStopped {
		t.Errorf("a crashed run with no options kept = %s, want stopped as before", r.State)
	}
	if rs, _ := f.st.RunStart(ctx, kept); rs.OnServerStart {
		t.Error("the continued run is still marked to continue on the next start")
	}
}

func TestReworkOnAStoppedRunContinuesItFirst(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	s := newStarts(f.st)
	f.b.start = s.start
	id := startedRun(t, f.b, s, "Next")
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: id, Key: "XY-3770", State: "review", Branch: "afm/xy-3770", PR: 1772}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.StopRun(ctx, api.RunRef(id)); err != nil {
		t.Fatal(err)
	}
	waitForStopped(t, f.b, id)

	got, err := f.b.Rework(ctx, api.RunRef(id), "XY-3770", api.ReworkOptions{Note: "rename the flag", By: "ana"})
	if err != nil {
		t.Fatalf("Rework: %v", err)
	}
	if got.RunID != id || got.PR != 1772 {
		t.Errorf("Rework = %+v, want run %d's pull request 1772", got, id)
	}
	if all := s.all(); len(all) != 2 || all[1].Continue != id {
		t.Errorf("starts = %+v, want run %d continued", all, id)
	}
	pending, err := f.st.PendingReworks(ctx, id)
	if err != nil || len(pending) != 1 || pending[0].Note != "rename the flag" {
		t.Errorf("pending reworks = %+v, %v; want the note kept for the run", pending, err)
	}
}

func TestReworkOfAHeldTicketOnAStoppedRunContinuesItFirst(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	s := newStarts(f.st)
	f.b.start = s.start
	id := startedRun(t, f.b, s, "Next")
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: id, Key: "XY-4062", State: "held", Branch: "afm/xy-4062", PR: 1791}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.StopRun(ctx, api.RunRef(id)); err != nil {
		t.Fatal(err)
	}
	waitForStopped(t, f.b, id)
	if _, err := f.b.Rework(ctx, api.RunRef(id), "XY-4062", api.ReworkOptions{Note: "fix the flaky test", By: "ana"}); err != nil {
		t.Fatalf("Rework: %v", err)
	}
	if all := s.all(); len(all) != 2 || all[1].Continue != id {
		t.Errorf("starts = %+v, want run %d continued", all, id)
	}
}

// A continued run builds the plan it was approved with, as the same run;
// it never makes or picks another plan.
func TestRunToBuildOfAContinueIsTheStoppedRunItself(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	r := runWithPlan(t, f.st, store.RunStopped, true)
	got, p, err := runToBuild(ctx, f.st, continueOf(r), "n", mustNotPlan(t))
	if err != nil || got.ID != r.ID || got.State != store.RunRunning || !p.Planned("DEV-28") {
		t.Errorf("runToBuild = run %d %s, %v; want run %d running with its plan", got.ID, got.State, err, r.ID)
	}
	if after, _ := f.st.GetRun(ctx, r.ID); after.State != store.RunRunning {
		t.Errorf("run recorded %s, want running", after.State)
	}
}

func TestRunToBuildRefusesAContinueItCannotMake(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, state string
		approved    bool
		want        string
	}{
		{"still running", store.RunRunning, true, "only a stopped run"},
		{"never approved", store.RunStopped, false, "never approved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBackendFixture(t)
			r := runWithPlan(t, f.st, tc.state, tc.approved)
			_, _, err := runToBuild(context.Background(), f.st, continueOf(r), "n", mustNotPlan(t))
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("runToBuild = %v, want a refusal saying %q", err, tc.want)
			}
		})
	}
}

func continueOf(r store.Run) cli.RunOptions {
	return cli.RunOptions{Project: r.Epic, GitHubRepo: r.Repo, Continue: r.ID}
}

// runWithPlan is a run in state with the fixture's plan, approved or not.
func runWithPlan(t *testing.T, st *store.Store, state string, approved bool) store.Run {
	t.Helper()
	ctx := context.Background()
	r, err := st.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "n", State: state, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	savePlan(t, st, r)
	if approved {
		if err := st.ApprovePlan(ctx, r.ID, "ana"); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// waitForStopped waits until run id is recorded as stopped and b no longer
// builds it: a run is recorded as ended a moment before its server lets it
// go, and until then continuing it is refused as already running.
func waitForStopped(t *testing.T, b *backend, id int64) {
	t.Helper()
	if !eventually(func() bool {
		r, err := b.st.GetRun(context.Background(), id)
		b.mu.Lock()
		_, live := b.active[id]
		b.mu.Unlock()
		return err == nil && r.State == store.RunStopped && !live
	}) {
		t.Fatalf("run %d never stopped and let go", id)
	}
}
