package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// blindProcs cannot tell whether any process runs, as when lsof fails, so
// a restart keeps every builder record it finds.
type blindProcs struct{}

func (blindProcs) InDir(context.Context, int, string) (bool, error) {
	return false, errors.New("lsof: exit status 1")
}

func (blindProcs) Stop(context.Context, int, time.Duration) error { return nil }

// deadConductor is a process id no system gives out, so an afm recorded
// with it has ended.
const deadConductor = 1 << 30

// letStop records the Stop hook letting DEV-1's builder end its turn, as
// the hub does when the turn ends.
func letStop(t *testing.T, r *rig) {
	t.Helper()
	const key = "DEV-1"
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: hub.EventStopAllowed,
		Subject: hub.BuilderName(key), Body: `{"agent":"` + hub.BuilderName(key) + `","ticket":"` + key + `","blocks":0}`}); err != nil {
		t.Fatal(err)
	}
}

// movableClock is a scheduler clock a test moves on.
type movableClock struct{ at atomic.Int64 }

func newMovableClock() *movableClock {
	c := &movableClock{}
	c.at.Store(time.Now().UnixNano())
	return c
}

func (c *movableClock) now() time.Time          { return time.Unix(0, c.at.Load()) }
func (c *movableClock) forward(d time.Duration) { c.at.Add(int64(d)) }

func TestABuildWhoseTurnEndedWithNoNextStepIsLoggedAndGivenAReason(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		after   time.Duration
		gated   bool // the build took its next step
		wantLog bool
	}{
		{"under ten minutes", turnEndedWait - time.Second, false, false},
		{"ten minutes with no next step", turnEndedWait, false, true},
		{"next step taken", turnEndedWait, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := newRig(t, "DEV-1")
			clock := newMovableClock()
			r.clock = clock.now
			s := r.scheduler(t, 1)
			logs := &lockedBuffer{}
			s.log = slog.New(slog.NewTextHandler(logs, nil))
			s.save(ctx, store.Ticket{Key: "DEV-1", State: StateBuilding, Attempts: 1})
			l := newLoop()
			l.inflight["DEV-1"] = true

			s.turnEnded("DEV-1")
			if tc.gated {
				s.nextStep("DEV-1")
			}
			clock.forward(tc.after)
			s.watchEndedTurns(ctx, l)
			s.watchEndedTurns(ctx, l)
			wantOverdueLogged(t, r, logs, tc.wantLog)
		})
	}
}

// wantOverdueLogged checks DEV-1's ended turn was logged once and given
// its reason, or, when not want, never logged.
func wantOverdueLogged(t *testing.T, r *rig, logs *lockedBuffer, want bool) {
	t.Helper()
	lines := logs.lines("turn ended with no next step")
	if !want {
		if len(lines) != 0 {
			t.Errorf("log lines = %q, want none", lines)
		}
		return
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "DEV-1") {
		t.Errorf("log lines = %q, want one naming DEV-1, logged once", lines)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateBuilding || !strings.Contains(tk.Waits, "ended its turn") {
		t.Errorf("DEV-1 = %s waiting %q, want building with why it waits", tk.State, tk.Waits)
	}
}

func TestAContinuedTicketWhoseSessionEndedAndNeverStartedIsHeldWithAReason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	clock := newMovableClock()
	r.clock = clock.now
	s := r.scheduler(t, 1)
	logs := &lockedBuffer{}
	s.log = slog.New(slog.NewTextHandler(logs, nil))
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateBuilding, Branch: "dev-1-title-dev-1", Attempts: 1}, "sess-1")
	l := newLoop()
	l.began = clock.now().Add(-time.Minute)
	l.continuing["DEV-1"] = &carried{run: r.runID, branch: "dev-1-title-dev-1", session: "sess-1", attempt: 1}
	l.leftByRestart(map[string]bool{"DEV-1": true})
	// Listed as waiting for the tracker, which never lists it ready.
	s.markQueued(ctx, l, "DEV-1", WaitTracker)
	letStop(t, r)

	s.watchEndedTurns(ctx, l)
	if tk := r.ticket(t, "DEV-1"); tk.State != StateQueued {
		t.Fatalf("DEV-1 = %s at once, want it left waiting for the tracker until %s pass", tk.State, turnEndedWait)
	}
	clock.forward(turnEndedWait + time.Minute)
	s.watchEndedTurns(ctx, l)

	tk := r.ticket(t, "DEV-1")
	if tk.State != StateHeld || !containsAll(tk.Waits, []string{"sess-1", "ended its turn"}) {
		t.Errorf("DEV-1 = %s waiting %q, want held with why", tk.State, tk.Waits)
	}
	if !l.seen["DEV-1"] || l.continuing["DEV-1"] != nil {
		t.Error("the held ticket is still to be continued")
	}
	if lines := logs.lines("turn ended with no next step"); len(lines) != 1 {
		t.Errorf("log lines = %q, want one", lines)
	}
}

// The builders afm continued after a restart ended their
// turns, yet their tickets showed building for over 20 minutes with no
// check, QA or push. A run restored with a ticket building, whose continued
// session then ends its turn, goes on to its checks, whatever the builder
// lock records.
func TestRestoredTicketWhoseContinuedSessionEndsItsTurnGoesOnToItsChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	r.sandboxes.kept = true
	r.tracker.state["DEV-1"] = "In Progress"
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateBuilding, Branch: "dev-1-title-dev-1", Attempts: 1}, "sess-1")
	// The earlier afm's record of the session it was running, which this
	// restart could not check, so it still says the builder runs.
	if _, err := r.store.TakeBuilder(ctx, store.Builder{TicketKey: "DEV-1", RunID: r.runID, Session: "sess-1",
		Dir: t.TempDir(), PID: 4242, Conductor: deadConductor}); err != nil {
		t.Fatal(err)
	}
	s := r.scheduler(t, 1)
	s.d.Procs = blindProcs{}
	logs := &lockedBuffer{}
	s.log = slog.New(slog.NewTextHandler(logs, nil))
	var checked atomic.Bool
	r.gate.onRun = func(key string, _ int) { checked.Store(key == "DEV-1") }

	done := runAsync(ctx, s)
	waitForTicket(t, r, "DEV-1", StateQueued, WaitBuilderRunning)
	letStop(t, r)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if n := len(r.builder.starts) + len(r.builder.resumes); n != 0 {
		t.Errorf("%d builder turns, want none: the continued session had ended its turn", n)
	}
	if !checked.Load() {
		t.Error("DEV-1 never reached its checks")
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
		t.Errorf("DEV-1 = %s, want done: checked, reviewed and pushed", tk.State)
	}
	if _, err := r.store.GetBuilder(ctx, "DEV-1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetBuilder after the run = %v, want the ended session's record freed", err)
	}
	if lines := logs.lines("ended its turn"); len(lines) == 0 || !containsAll(lines[0], []string{"DEV-1", "sess-1"}) {
		t.Errorf("log lines = %q, want the ended turn logged with the ticket and session", lines)
	}
}

// A ticket afm continued after a restart started, its
// session ended its turn, it was held for a decision, a person resumed it,
// and it waited in the queue for a builder. Ten minutes on, afm held it
// again for the session that had ended before the resume, saying afm had
// restarted when it had not. A ticket a person resumed, queued past
// turnEndedWait, stays queued.
func TestATicketAPersonResumedIsNotHeldForAnEndedTurnWhileItWaitsInTheQueue(t *testing.T) {
	t.Parallel()
	for _, why := range []string{WaitBuilder, WaitCapacity} {
		t.Run(why, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := newRig(t, "DEV-1")
			clock := newMovableClock()
			r.clock = clock.now
			s := r.scheduler(t, 1)
			s.d.Decisions = r.store
			l := heldAndResumedAfterARestart(t, r, s, clock.now())
			if why == WaitBuilder {
				s.queue(ctx, l, map[string]bool{"DEV-1": true})
			} else {
				s.markQueued(ctx, l, "DEV-1", why)
			}
			clock.forward(turnEndedWait + time.Minute)
			s.watchEndedTurns(ctx, l)

			if tk := r.ticket(t, "DEV-1"); tk.State != StateQueued {
				t.Errorf("DEV-1 = %s waiting %q, want still queued", tk.State, tk.Waits)
			}
			if l.continuing["DEV-1"] == nil || l.seen["DEV-1"] {
				t.Error("the resumed DEV-1 is no longer to be built on its work")
			}
		})
	}
}

// heldAndResumedAfterARestart plays DEV-1 up to its resume: afm
// continues it at a start at began, it starts, its session ends its turn,
// it is held for a decision and a person resumes it. It returns the loop.
func heldAndResumedAfterARestart(t *testing.T, r *rig, s *Scheduler, began time.Time) *loop {
	t.Helper()
	ctx := context.Background()
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateBuilding, Branch: "dev-1-title-dev-1", Attempts: 1}, "sess-1")
	l := newLoop()
	l.began = began
	s.carryOn(ctx, l)
	if l.continuing["DEV-1"] == nil {
		t.Fatal("DEV-1 was not continued after the restart")
	}
	l.seen["DEV-1"], l.inflight["DEV-1"] = true, true
	s.takeCarried(ctx, l, "DEV-1")
	letStop(t, r)
	delete(l.inflight, "DEV-1")
	s.save(ctx, store.Ticket{Key: "DEV-1", State: StateHeld, Waits: "held for decision 1", Branch: "dev-1-title-dev-1", Attempts: 1})
	l.keepHeld("DEV-1")
	if err := s.resumeByDecision(ctx, "DEV-1", store.Resume{TicketKey: "DEV-1", By: "Naresh", Reason: reasonHeldForDecision + "1"}); err != nil {
		t.Fatal(err)
	}
	s.reopenResumed(ctx, l)
	if l.continuing["DEV-1"] == nil {
		t.Fatal("the resumed DEV-1 lost its work to build on")
	}
	return l
}

// A continued ticket is held for its ended turn as "after afm restarted"
// only when its session started before the restart.
func TestAnEndedContinuedTurnSaysAfmRestartedOnlyForASessionFromBeforeIt(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		sessionBefore bool
		want          bool
	}{
		{"session started before the restart", true, true},
		{"session started after the restart", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := newRig(t, "DEV-1")
			clock := newMovableClock()
			r.clock = clock.now
			s := r.scheduler(t, 1)
			savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateBuilding, Branch: "dev-1-title-dev-1", Attempts: 1}, "sess-1")
			sess, err := r.store.GetSession(ctx, r.runID, "sess-1")
			if err != nil {
				t.Fatal(err)
			}
			l := newLoop()
			l.began = sess.CreatedAt.Add(-time.Hour)
			if tc.sessionBefore {
				l.began = sess.CreatedAt.Add(time.Nanosecond)
			}
			l.continuing["DEV-1"] = &carried{run: r.runID, branch: "dev-1-title-dev-1", session: "sess-1", attempt: 1}
			l.leftByRestart(map[string]bool{"DEV-1": true})
			time.Sleep(time.Millisecond)
			letStop(t, r)
			clock.forward(turnEndedWait + time.Hour)
			s.watchEndedTurns(ctx, l)

			tk := r.ticket(t, "DEV-1")
			if tk.State != StateHeld || !containsAll(tk.Waits, []string{"sess-1", "ended its turn"}) {
				t.Fatalf("DEV-1 = %s waiting %q, want held with why", tk.State, tk.Waits)
			}
			if got := strings.Contains(tk.Waits, "after afm restarted"); got != tc.want {
				t.Errorf("waits %q says afm restarted = %v, want %v", tk.Waits, got, tc.want)
			}
		})
	}
}
