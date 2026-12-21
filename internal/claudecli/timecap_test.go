package claudecli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// A project's turn timeout changes while its run builds; the next turn
// is held to it.
func TestANewTimeCapAppliesToTheNextTurn(t *testing.T) {
	r, _ := testRunner(t, time.Hour)
	if err := r.SetTimeCap(0); err == nil {
		t.Fatal("SetTimeCap(0): want a refusal")
	}
	if err := r.SetTimeCap(300 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	_, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "hang cap"})
	if !errors.Is(err, ErrTimeCap) || !strings.Contains(err.Error(), "300ms") {
		t.Fatalf("err = %v, want ErrTimeCap after the new 300ms", err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("Start took %v after a 300ms cap", took)
	}
}

// A builder waiting on run_check longer than its turn has left is not
// killed: the wait is not the builder's own time.
func TestAWaitOnRunCheckDoesNotCountAgainstTheTimeCap(t *testing.T) {
	r, _ := testRunner(t, time.Second)
	res, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "checkwait cw"})
	if err != nil {
		t.Fatalf("Start: %v, want the turn to finish after its 2s check wait under a 1s cap", err)
	}
	if res.Report == nil || res.Report.Status != "done" {
		t.Errorf("report = %+v, want done", res.Report)
	}
}

// The cap still holds the turn's own work after a check, and the kill
// names the check it waited on and for how long, so the operator can tell
// it from a builder that looped.
func TestTheTimeCapStillHoldsTheTurnsOwnWorkAndNamesItsCheckWaits(t *testing.T) {
	r, _ := testRunner(t, time.Second)
	began := time.Now()
	_, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "checkthenhang ch"})
	if !errors.Is(err, ErrTimeCap) {
		t.Fatalf("err = %v, want ErrTimeCap", err)
	}
	for _, want := range []string{"after 1s", "not counting", "run_check make test for "} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to say %q", err, want)
		}
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("Start took %v; the cap did not hold after the check", took)
	}
}

// The clock pauses while any check call is pending, overlapping or not,
// counts again once the last returns, ignores other tools, and a kill
// names a check still running with how long it has run.
func TestTheTurnClockPausesOnCheckCalls(t *testing.T) {
	now := time.Unix(0, 0)
	expired := make(chan struct{}, 1)
	c := startClock(time.Hour, func() { expired <- struct{}{} })
	defer c.stop()
	c.now = func() time.Time { return now }
	c.since = now

	now = now.Add(10 * time.Minute)
	c.toolStarted("t1", "Bash", nil) // not a check: still counted
	c.toolStarted("c1", "mcp__afm__run_check", []byte(`{"check":"make test"}`))
	now = now.Add(5 * time.Minute)
	c.toolStarted("c2", "mcp__afm__stack_test", []byte(`{"test":"TestX","package":"./api"}`))
	now = now.Add(40 * time.Minute)
	c.toolEnded("c1")
	if !c.since.IsZero() {
		t.Fatal("the clock counted again while stack_test was still pending")
	}
	now = now.Add(20 * time.Minute)
	got := c.killed()
	for _, want := range []string{
		"agent killed after 1h0m0s of its own work",
		"run_check make test for 45m0s",
		"stack_test test TestX in ./api for 1h0m0s, still running",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("killed() = %q, want it to say %q", got, want)
		}
	}
	c.toolEnded("c2")
	if c.used != 10*time.Minute || c.since != now {
		t.Errorf("used %v since %v, want 10m counted and counting from now", c.used, c.since)
	}
	select {
	case <-expired:
		t.Error("the cap expired after 10m of counted time")
	default:
	}
	plain := startClock(time.Minute, func() {})
	defer plain.stop()
	if plain.killed() != "agent killed after 1m0s" {
		t.Errorf("a turn with no check waits: killed() = %q", plain.killed())
	}
}
