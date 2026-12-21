package store

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestIntakeStageIsRecordedWithWhenItStarted(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d, err := s.CreateIntake(ctx, IntakeDoc{Name: "prd", Version: "1", Epic: "DEV-1", Format: "markdown"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d.Stage != "" || !d.StageAt.IsZero() {
		t.Errorf("new intake stage %q at %v, want none", d.Stage, d.StageAt)
	}
	if err := s.SetIntakeStage(ctx, d.ID, "reviewing", ""); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetIntake(ctx, d.ID)
	if err != nil || got.Stage != "reviewing" || got.StageAt.IsZero() || got.StageError != "" {
		t.Errorf("after starting review: %+v, %v", got, err)
	}
	if err := s.SetIntakeStage(ctx, d.ID, "failed", "review: the agent stopped"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetIntake(ctx, d.ID)
	if got.Stage != "failed" || got.StageError != "review: the agent stopped" {
		t.Errorf("after failing: %+v", got)
	}
	if err := s.SetIntakeStage(ctx, d.ID+5, "reviewing", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown intake: %v, want ErrNotFound", err)
	}
}

// pausingClock pauses its caller on its call after the first until let
// go, so a test can read the store while a write is between two steps.
type pausingClock struct {
	calls  atomic.Int32
	paused chan struct{}
	resume chan struct{}
}

func (c *pausingClock) now() time.Time {
	if c.calls.Add(1) == 2 {
		close(c.paused)
		<-c.resume
	}
	return time.Now().UTC()
}

// A stage and its event land together: a reader never sees the stage
// moved without its event, which a follower and a status read rely on.
func TestIntakeStageMovesWithItsEvent(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d, err := s.CreateIntake(ctx, IntakeDoc{Name: "prd", Version: "1", Epic: "DEV-1", Format: "markdown"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	clock := &pausingClock{paused: make(chan struct{}), resume: make(chan struct{})}
	s.now = clock.now
	done := make(chan error, 1)
	go func() {
		_, err := s.MoveIntakeStage(ctx, d.ID, "drafting", "", `{"stage":"drafting"}`)
		done <- err
	}()
	select {
	case <-clock.paused:
		got, err := s.GetIntake(ctx, d.ID)
		evs, lerr := s.ListIntakeEvents(ctx, d.ID, 0)
		if err != nil || lerr != nil || (got.Stage == "drafting") != (len(evs) == 1) {
			t.Errorf("mid-write: stage %q, events %+v (%v, %v); want both or neither", got.Stage, evs, err, lerr)
		}
		close(clock.resume)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	}
	s.now = func() time.Time { return time.Now().UTC() }
	got, err := s.GetIntake(ctx, d.ID)
	evs, lerr := s.ListIntakeEvents(ctx, d.ID, 0)
	if err != nil || lerr != nil || got.Stage != "drafting" || len(evs) != 1 || evs[0].Kind != "intake_stage" || evs[0].Body != `{"stage":"drafting"}` {
		t.Errorf("after: %+v, events %+v (%v, %v)", got, evs, err, lerr)
	}
	if _, err := s.MoveIntakeStage(ctx, d.ID+5, "drafting", "", "{}"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown intake: %v, want ErrNotFound", err)
	}
	if evs, _ := s.ListIntakeEvents(ctx, d.ID+5, 0); len(evs) != 0 {
		t.Errorf("unknown intake has events %+v", evs)
	}
}

func TestIntakeEventsListAfterAnID(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d, err := s.CreateIntake(ctx, IntakeDoc{Name: "prd", Version: "1", Epic: "DEV-1", Format: "markdown"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.AppendIntakeEvent(ctx, IntakeEvent{IntakeID: d.ID, Kind: "agent_text", Subject: "intake-review", Body: `{"text":"reading"}`})
	if err != nil || first.ID == 0 || first.CreatedAt.IsZero() {
		t.Fatalf("append = %+v, %v", first, err)
	}
	if _, err := s.AppendIntakeEvent(ctx, IntakeEvent{IntakeID: d.ID, Kind: "intake_stage", Body: `{"stage":"drafting"}`}); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListIntakeEvents(ctx, d.ID, 0)
	if err != nil || len(all) != 2 || all[0] != first {
		t.Fatalf("all = %+v, %v", all, err)
	}
	after, err := s.ListIntakeEvents(ctx, d.ID, first.ID)
	if err != nil || len(after) != 1 || after[0].Kind != "intake_stage" {
		t.Errorf("after %d = %+v, %v", first.ID, after, err)
	}
	if other, _ := s.ListIntakeEvents(ctx, d.ID+1, 0); len(other) != 0 {
		t.Errorf("another intake's events = %+v, want none", other)
	}
}
