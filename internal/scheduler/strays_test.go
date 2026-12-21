package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// strayBuilder starts a real process in dir that leads its own group, as an
// agent the Claude CLI runner started does, and reaps it when it ends. The
// returned channel closes once it has ended.
func strayBuilder(t *testing.T, dir string) (int, <-chan struct{}) {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "sleep", "120")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(ended)
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-ended
	})
	return cmd.Process.Pid, ended
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestRestartStopsAStrayBuilderInTheWorktreeBeforeResuming(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	r.sandboxes.kept = true
	r.tracker.state["DEV-1"] = "In Progress"
	// The server crashed while DEV-1 built: its builder's process lives on
	// in the worktree, and the store still records it running.
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateBuilding, Branch: "dev-1-title-dev-1", Attempts: 1}, "sess-1")
	dir := t.TempDir()
	pid, ended := strayBuilder(t, dir)
	if _, err := r.store.TakeBuilder(ctx, store.Builder{TicketKey: "DEV-1", RunID: r.runID, Session: "sess-1", Dir: dir, PID: pid}); err != nil {
		t.Fatal(err)
	}
	var strayGone, resumed atomic.Bool
	r.builder.onResume = func(string) {
		resumed.Store(true)
		strayGone.Store(isClosed(ended))
	}
	s := r.scheduler(t, 1)
	logs := &lockedBuffer{}
	s.log = slog.New(slog.NewTextHandler(logs, nil))

	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !resumed.Load() || !strayGone.Load() {
		t.Errorf("resumed %v with the stray stopped %v, want the stray stopped before the builder resumed", resumed.Load(), strayGone.Load())
	}
	if !isClosed(ended) {
		t.Error("the stray builder still runs")
	}
	lines := logs.lines("stopped a stray builder")
	if len(lines) != 1 || !containsAll(lines[0], []string{"DEV-1", strconv.Itoa(pid), "sess-1"}) {
		t.Errorf("log lines = %q, want one naming the ticket, its process and its session", lines)
	}
	if _, err := r.store.GetBuilder(ctx, "DEV-1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetBuilder after the run = %v, want the stray's record freed", err)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
		t.Errorf("DEV-1 = %s, want done", tk.State)
	}
}

func TestRestartFreesARecordWhoseProcessHasEndedOrMovedOn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t)
	// The recorded process runs, but in another directory: the system gave
	// its pid to some other process, which must be left alone.
	pid, ended := strayBuilder(t, t.TempDir())
	if _, err := r.store.TakeBuilder(ctx, store.Builder{TicketKey: "DEV-1", RunID: r.runID, Dir: t.TempDir(), PID: pid}); err != nil {
		t.Fatal(err)
	}
	if err := runBounded(t, r.scheduler(t, 1)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if isClosed(ended) {
		t.Error("a process outside the worktree was stopped")
	}
	if _, err := r.store.GetBuilder(ctx, "DEV-1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetBuilder after the run = %v, want the stale record freed", err)
	}
}

func TestRestartLeavesABuilderOfALiveAfmAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t)
	other, err := r.store.CreateRun(ctx, store.Run{Epic: "other", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pid, ended := strayBuilder(t, dir)
	// Another run of this same afm builds DEV-9 now.
	if _, err := r.store.TakeBuilder(ctx, store.Builder{TicketKey: "DEV-9", RunID: other.ID, Dir: dir, PID: pid}); err != nil {
		t.Fatal(err)
	}
	if err := runBounded(t, r.scheduler(t, 1)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if isClosed(ended) {
		t.Error("a live run's builder was stopped")
	}
	if _, err := r.store.GetBuilder(ctx, "DEV-9"); err != nil {
		t.Errorf("GetBuilder = %v, want a live run's builder kept", err)
	}
}

func TestRestartStopsAStrayOfAnAfmThatHasEnded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t)
	other, err := r.store.CreateRun(ctx, store.Run{Epic: "other", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pid, ended := strayBuilder(t, dir)
	// An afm process that has ended took it, for another run.
	if _, err := r.store.TakeBuilder(ctx, store.Builder{TicketKey: "DEV-9", RunID: other.ID, Dir: dir, PID: pid, Conductor: 1 << 22}); err != nil {
		t.Fatal(err)
	}
	if err := runBounded(t, r.scheduler(t, 1)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !isClosed(ended) {
		t.Error("the stray of an ended afm still runs")
	}
	if _, err := r.store.GetBuilder(ctx, "DEV-9"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetBuilder = %v, want the ended afm's record freed", err)
	}
}

func TestScalerNeverAssignsATicketThatHasABuilderRunning(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	other, err := r.store.CreateRun(ctx, store.Run{Epic: "other", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	// Another run of this afm has a builder on DEV-1 now.
	held, err := r.store.TakeBuilder(ctx, store.Builder{TicketKey: "DEV-1", RunID: other.ID, Session: "sess-other"})
	if err != nil {
		t.Fatal(err)
	}
	s := r.scheduler(t, 2)
	done := runAsync(ctx, s)
	waitForTicket(t, r, "DEV-1", StateQueued, WaitBuilderRunning)
	r.builder.mu.Lock()
	starts := len(r.builder.starts)
	r.builder.mu.Unlock()
	if starts != 0 {
		t.Errorf("%d builders started on DEV-1 while another ran, want none", starts)
	}
	// Once that builder ends, the ticket builds.
	if err := r.store.ReleaseBuilder(ctx, "DEV-1", held.Holder); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
		t.Errorf("DEV-1 = %s, want done once the other builder ended", tk.State)
	}
}

func TestStartReadySkipsATicketAlreadyBuildingInTheRun(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 2)
	l := newLoop()
	l.inflight["DEV-1"] = true
	s.startReady(context.Background(), l, []tracker.Ticket{readyTicket("DEV-1")})
	// Launching a build marks the ticket seen as it starts the builder.
	if l.seen["DEV-1"] {
		t.Error("a second build was launched for a ticket already building")
	}
	if tk, err := r.store.GetTicket(context.Background(), r.runID, "DEV-1"); err == nil {
		t.Errorf("DEV-1 = %+v, want its row left to the build that runs", tk)
	}
}

func TestARefusedBuilderHoldsTheTicketWithoutResumingOrStallingIt(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	refused := fmt.Errorf("builder of DEV-1: %w", &store.BuilderHeldError{Running: store.Builder{TicketKey: "DEV-1", Session: "sess-other"}})
	r.builder.scripts["DEV-1"] = []turn{{err: refused, noSession: true}}
	s := r.scheduler(t, 1)
	logs := &lockedBuffer{}
	s.log = slog.New(slog.NewTextHandler(logs, nil))
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(r.builder.resumes); n != 0 {
		t.Errorf("%d resumes of a refused builder, want none: resuming starts a second builder", n)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateHeld {
		t.Errorf("DEV-1 = %s, want it held for a person, not stalled over the builder that runs", tk.State)
	}
	if got := r.sandboxes.failedKeys(); len(got) != 0 {
		t.Errorf("recovery refs made for %v, want none: the worktree is the running builder's", got)
	}
	if lines := logs.lines("refused"); len(lines) == 0 {
		t.Error("the refusal was not logged")
	}
}
