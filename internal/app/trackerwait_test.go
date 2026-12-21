package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

const trackerTimeout = "command tracker list_ready: timed out after 30s"

// trackerEvent records run runID's scheduler waiting on its tracker, or
// back from it, as the scheduler records them.
func trackerEvent(t *testing.T, st *store.Store, runID int64, kind string, w scheduler.TrackerWait) {
	t.Helper()
	body, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendEvent(context.Background(), store.Event{RunID: runID, Kind: kind, Subject: "run", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// While a run rides out a failing tracker, afm status shows it waiting on
// the tracker with the last error and when it next tries; once the tracker
// answers, it no longer does.
func TestStatusShowsTheRunWaitingOnTheTracker(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	since := time.Date(2026, 12, 11, 2, 17, 0, 0, time.UTC)
	w := scheduler.TrackerWait{Error: trackerTimeout, Since: since, NextTry: since.Add(time.Minute), Tries: 2}
	trackerEvent(t, f.st, f.run.ID, scheduler.EventTrackerWaiting, w)
	st, err := f.b.RunStatus(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	got := st.Run.TrackerWait
	if got == nil || got.Error != trackerTimeout || !got.NextTry.Equal(w.NextTry) || !got.Since.Equal(since) || got.Tries != 2 {
		t.Fatalf("run's TrackerWait = %+v, want the last error and the next try", got)
	}
	next := w.NextTry.In(time.Local).Format("15:04:05")
	if !strings.Contains(st.Text, "Waiting on the tracker") || !strings.Contains(st.Text, trackerTimeout) || !strings.Contains(st.Text, next) {
		t.Errorf("status text = %q, want it waiting on the tracker with %q and %s", st.Text, trackerTimeout, next)
	}

	trackerEvent(t, f.st, f.run.ID, scheduler.EventTrackerBack, w)
	st, err = f.b.RunStatus(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if st.Run.TrackerWait != nil || strings.Contains(st.Text, "Waiting on the tracker") {
		t.Errorf("run's TrackerWait = %+v, text %q; want none once the tracker answers", st.Run.TrackerWait, st.Text)
	}
}

// A run that ended while it waited on the tracker does not show it waiting.
func TestAnEndedRunDoesNotWaitOnTheTracker(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	trackerEvent(t, f.st, f.run.ID, scheduler.EventTrackerWaiting, scheduler.TrackerWait{Error: trackerTimeout, Tries: 1})
	if err := f.st.SetRunState(ctx, f.run.ID, store.RunStopped); err != nil {
		t.Fatal(err)
	}
	st, err := f.b.RunStatus(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if st.Run.TrackerWait != nil {
		t.Errorf("run's TrackerWait = %+v, want none for a stopped run", st.Run.TrackerWait)
	}
}

// Home shows a building run waiting on the tracker: what it waits for, the
// last error, and when afm reads the tracker again.
func TestHomeShowsTheRunWaitingOnTheTracker(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	r := homeRun(t, f.st, "Shop", store.RunRunning, "", map[string]string{"DEV-40": scheduler.StateQueued}, "DEV-40")
	since := time.Date(2026, 12, 11, 2, 17, 0, 0, time.UTC)
	w := scheduler.TrackerWait{Error: trackerTimeout, Since: since, NextTry: since.Add(time.Minute), Tries: 2}
	trackerEvent(t, f.st, r.ID, scheduler.EventTrackerWaiting, w)
	a := homeCard(t, home(t, f.b), "Shop").Activity
	if want := fmt.Sprintf("run %d waits on the tracker", r.ID); !strings.HasPrefix(a.Now.Text, want) {
		t.Errorf("now = %q; want it to start %q", a.Now.Text, want)
	}
	p := a.Problem
	if p == nil || !strings.Contains(p.Text, trackerTimeout) || p.At == nil || !p.At.Equal(since) || p.RetryAt == nil || !p.RetryAt.Equal(w.NextTry) {
		t.Fatalf("problem = %+v; want the last error, since when, and the next try", p)
	}
	if want := "afm reads the tracker again at " + w.NextTry.In(time.Local).Format("15:04:05"); !strings.HasPrefix(p.Then, want) {
		t.Errorf("then = %q; want it to start %q", p.Then, want)
	}
}

// A run the tracker stopped is stopped, not ended in an afm error: it can
// be continued, and Home names afm run --continue as the way back.
func TestATrackerThatKeptFailingStopsTheRun(t *testing.T) {
	t.Parallel()
	st, r := endingRun(t)
	savePlan(t, st, r)
	withTickets(t, st, r, "DEV-28=queued")
	down := fmt.Errorf("list ready tickets: %w for 15m0s: %w", scheduler.ErrTrackerDown, errors.New(trackerTimeout))
	endWith(st, r.ID, down, false)
	got, err := st.GetRun(context.Background(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.RunStopped {
		t.Errorf("run = %s; want stopped", got.State)
	}
	a, ok := stoppedLines(activityIn{stage: api.EpicBuilding, epic: api.Epic{EpicBuildState: api.EpicBuildState{BuildRun: r.ID, BuildRunState: got.State}}})
	if want := fmt.Sprintf("afm run --continue %d", r.ID); !ok || !strings.Contains(a.Next.Text, want) {
		t.Errorf("Home next = %q; want it to name %q", a.Next.Text, want)
	}
}
