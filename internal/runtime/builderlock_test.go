package runtime

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// blockingRuntime is a runtime whose turns name their session, report a
// process, then wait until released, so a test can start a second turn
// while the first runs.
type blockingRuntime struct {
	running chan struct{} // receives once per turn, as it starts waiting
	release chan struct{}

	mu     sync.Mutex
	starts int
}

func newBlockingRuntime() *blockingRuntime {
	return &blockingRuntime{running: make(chan struct{}, 4), release: make(chan struct{})}
}

func (b *blockingRuntime) Name() string               { return "blocking" }
func (b *blockingRuntime) Capabilities() []Capability { return All() }

func (b *blockingRuntime) Start(ctx context.Context, req Request) (Result, error) {
	return b.turn(ctx, req, "sess-running")
}

func (b *blockingRuntime) Resume(ctx context.Context, req Request) (Result, error) {
	return b.turn(ctx, req, req.SessionID)
}

func (b *blockingRuntime) turn(_ context.Context, req Request, session string) (Result, error) {
	b.mu.Lock()
	b.starts++
	b.mu.Unlock()
	if req.OnStart != nil {
		req.OnStart(4242)
	}
	req.OnEvent(Event{Kind: EventSession, SessionID: session})
	b.running <- struct{}{}
	<-b.release
	return Result{SessionID: session, Text: "done"}, nil
}

func (b *blockingRuntime) turns() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.starts
}

func TestDriverRefusesASecondBuilderForATicketWhileOneRuns(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	rt := newBlockingRuntime()
	var logs bytes.Buffer
	d, err := NewDriver(rt, f.st, DriverConfig{RunID: f.run.ID, Needs: []Capability{HubTools},
		Log: slog.New(slog.NewTextHandler(&logs, nil)), Procs: fixedProcs(true)})
	if err != nil {
		t.Fatal(err)
	}

	first := make(chan error, 1)
	go func() {
		_, err := d.Start(ctx, Request{Agent: builder, Dir: "/w/dev-1", Prompt: "build it"})
		first <- err
	}()
	<-rt.running

	held, err := f.st.GetBuilder(ctx, builder.Ticket)
	if err != nil {
		t.Fatalf("GetBuilder while the first runs: %v", err)
	}
	if held.Session != "sess-running" || held.PID != 4242 || held.Dir != "/w/dev-1" || held.RunID != f.run.ID {
		t.Errorf("running builder = %+v, want its session, process, worktree and run", held)
	}

	_, err = d.Resume(ctx, Request{Agent: builder, Dir: "/w/dev-1", SessionID: "sess-second", Prompt: "go on"})
	if !errors.Is(err, store.ErrBuilderRunning) {
		t.Fatalf("second builder turn = %v, want a refusal wrapping store.ErrBuilderRunning", err)
	}
	if n := rt.turns(); n != 1 {
		t.Errorf("runtime ran %d turns, want 1: the second must never start", n)
	}
	line := logs.String()
	if !strings.Contains(line, "sess-running") || !strings.Contains(line, "sess-second") || !strings.Contains(line, "DEV-1") {
		t.Errorf("log = %q, want the refusal logged with the ticket and both session ids", line)
	}

	close(rt.release)
	if err := <-first; err != nil {
		t.Fatalf("first builder turn: %v", err)
	}
	if _, err := f.st.GetBuilder(ctx, builder.Ticket); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetBuilder after the turn ended = %v, want it freed", err)
	}
}

func TestDriverConcurrentBuilderStartsYieldOneBuilderAndOneRefusal(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	rt := newBlockingRuntime()
	d := f.driver(t, rt, HubTools)

	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := d.Start(ctx, Request{Agent: builder, Dir: "/w/dev-1", Prompt: "build it"})
			errs <- err
		}()
	}
	// One turn runs; the other is refused without waiting for it.
	refused := <-errs
	if !errors.Is(refused, store.ErrBuilderRunning) {
		t.Fatalf("one start = %v, want a refusal wrapping store.ErrBuilderRunning", refused)
	}
	<-rt.running
	close(rt.release)
	if err := <-errs; err != nil {
		t.Fatalf("the other start: %v", err)
	}
	if n := rt.turns(); n != 1 {
		t.Errorf("runtime ran %d turns, want 1", n)
	}
}

func TestDriverLetsDifferentTicketsAndOtherRolesRunTogether(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	rt := newBlockingRuntime()
	d := f.driver(t, rt, HubTools)

	errs := make(chan error, 3)
	for _, a := range []Agent{builder, BuilderFor("DEV-2"), {Role: "qa", Ticket: "DEV-1"}} {
		go func() {
			_, err := d.Start(ctx, Request{Agent: a, Prompt: "go"})
			errs <- err
		}()
	}
	for range 3 {
		<-rt.running
	}
	close(rt.release)
	for range 3 {
		if err := <-errs; err != nil {
			t.Errorf("turn: %v", err)
		}
	}
}

// fixedProcs says every builder process runs in its worktree, or none does.
type fixedProcs bool

func (p fixedProcs) InDir(context.Context, int, string) (bool, error) { return bool(p), nil }

// a builder record afm cannot confirm runs, as one an ended
// session left, does not refuse the next builder; afm logs that it ignored
// it, naming its session.
func TestDriverIgnoresABuilderRecordItCannotConfirmRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		stale store.Builder
	}{
		{"its process ended", store.Builder{TicketKey: "DEV-1", Session: "ff72d1c7", Dir: "/w/removed", PID: 4242}},
		{"its afm ended before it named a process", store.Builder{TicketKey: "DEV-1", Session: "ff72d1c7", Conductor: 1 << 30}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runsOverStale(t, tc.stale)
		})
	}
}

// runsOverStale runs a builder turn over the stale record and checks it
// ran, logged the record as ignored and left no record behind.
func runsOverStale(t *testing.T, stale store.Builder) {
	t.Helper()
	ctx := context.Background()
	f := newFixture(t)
	stale.RunID = f.run.ID
	if _, err := f.st.TakeBuilder(ctx, stale); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	d, err := NewDriver(&fakeRuntime{caps: All()}, f.st, DriverConfig{RunID: f.run.ID, Needs: []Capability{HubTools},
		Log: slog.New(slog.NewTextHandler(&logs, nil)), Procs: fixedProcs(false)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Resume(ctx, Request{Agent: builder, Dir: "/w/dev-1", SessionID: "sess-new", Prompt: "go on"}); err != nil {
		t.Fatalf("builder turn = %v, want it to run over the stale record", err)
	}
	line := logs.String()
	if !strings.Contains(line, "ignored") || !strings.Contains(line, "ff72d1c7") || !strings.Contains(line, "DEV-1") {
		t.Errorf("log = %q, want the ignored record logged with the ticket and its session", line)
	}
	if _, err := f.st.GetBuilder(ctx, builder.Ticket); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetBuilder after the turn = %v, want no record left", err)
	}
}

// A builder whose process still runs, or whose afm has only just taken it
// and not yet named its process, still refuses a second.
func TestDriverStillRefusesABuilderItConfirmsRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		procs fixedProcs
		held  store.Builder
	}{
		{"its process runs in its worktree", true, store.Builder{TicketKey: "DEV-1", Session: "sess-1", Dir: "/w/dev-1", PID: 4242}},
		{"just taken by this afm", false, store.Builder{TicketKey: "DEV-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.held.RunID = f.run.ID
			if _, err := f.st.TakeBuilder(ctx, tc.held); err != nil {
				t.Fatal(err)
			}
			rt := &fakeRuntime{caps: All()}
			d, err := NewDriver(rt, f.st, DriverConfig{RunID: f.run.ID, Needs: []Capability{HubTools}, Procs: tc.procs})
			if err != nil {
				t.Fatal(err)
			}
			_, err = d.Resume(ctx, Request{Agent: builder, Dir: "/w/dev-1", SessionID: "sess-new", Prompt: "go on"})
			if !errors.Is(err, store.ErrBuilderRunning) {
				t.Fatalf("builder turn = %v, want a refusal wrapping store.ErrBuilderRunning", err)
			}
			if len(rt.resumes) != 0 {
				t.Errorf("runtime ran %d turns, want none", len(rt.resumes))
			}
		})
	}
}
