package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// While a run builds, its conductor runs the checks builders ask for with
// run_check.
func TestWhileBuildingTheConductorRunsAskedForChecks(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	var got checkrun.Result
	err := withChecks(ctx, f.st, f.run.ID, runChecks{}, nil, func(ctx context.Context) error {
		appendBody(t, f.st, f.run.ID, checkrun.EventChecks,
			checkrun.Set{Dir: t.TempDir(), Checks: []checkrun.Check{{Name: "make test", Command: "echo ok"}}, Timeout: time.Minute})
		id := appendBody(t, f.st, f.run.ID, checkrun.EventRequested, checkrun.Request{Check: "make test", Agent: "builder-DEV-1", By: "builder"})
		got = awaitResult(ctx, t, f.st, f.run.ID, id)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Passed || got.Output != "ok" {
		t.Errorf("result = %+v", got)
	}
}

func appendBody(t *testing.T, st *store.Store, runID int64, kind string, v any) int64 {
	t.Helper()
	b, _ := json.Marshal(v)
	e, err := st.AppendEvent(context.Background(), store.Event{RunID: runID, Kind: kind, Subject: "DEV-1", Body: string(b)})
	if err != nil {
		t.Fatal(err)
	}
	return e.ID
}

func awaitResult(ctx context.Context, t *testing.T, st *store.Store, runID, id int64) checkrun.Result {
	t.Helper()
	var res checkrun.Result
	var done bool
	var err error
	waitUntil(t, "the conductor to run the check", func() bool {
		res, done, err = checkrun.Finished(ctx, st, runID, "DEV-1", id)
		return err != nil || done
	})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// A check timeout changed while the run goes on reaches the next in-stack
// check a builder asks for, though its build recorded the ticket's checks
// with the old one. The run's gates take the change, and the
// conductor's check runner reads it from them.
func TestAChangedCheckTimeoutReachesTheNextAskedForInStackCheck(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	g, err := review.New(nil, review.Config{StackChecks: []review.Check{{Name: "make e2e", Command: "make e2e"}},
		InStack: inStack{}, MaxRounds: 2, CheckTimeout: 30 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	var started time.Duration
	err = withChecks(ctx, f.st, f.run.ID, runChecks{timeout: gateCheckTimeout(g)}, nil, func(ctx context.Context) error {
		appendBody(t, f.st, f.run.ID, checkrun.EventChecks, checkrun.Set{Dir: t.TempDir(),
			Checks: []checkrun.Check{{Name: "make e2e", Command: "make e2e", InStack: true}}, Timeout: 30 * time.Minute})
		liveParts{gates: []*review.Gate{g}}.SetLimits(2, time.Hour)
		id := appendBody(t, f.st, f.run.ID, checkrun.EventRequested, checkrun.Request{Check: "make e2e", Agent: "builder-DEV-1", By: "builder"})
		awaitResult(ctx, t, f.st, f.run.ID, id)
		started = startedTimeout(t, f.st, f.run.ID, id)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if started != time.Hour {
		t.Errorf("the in-stack check started with timeout %s, want the run's new 1h", started)
	}
}

// startedTimeout is the timeout request id's check_started event gives.
func startedTimeout(t *testing.T, st *store.Store, runID, id int64) time.Duration {
	t.Helper()
	evs, err := st.ListSubjectEvents(context.Background(), runID, "DEV-1", checkrun.EventStarted)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		var s checkrun.Started
		if err := json.Unmarshal([]byte(e.Body), &s); err != nil {
			t.Fatal(err)
		}
		if s.Request == id {
			return s.Timeout
		}
	}
	t.Fatalf("no check_started for request %d", id)
	return 0
}

// The CLI waits for one hub call as long as a turn may run, and never less
// than a check may.
func TestHubToolTimeout(t *testing.T) {
	t.Parallel()
	tests := []struct {
		turn, check, want time.Duration
	}{
		{turn: 90 * time.Minute, check: 30 * time.Minute, want: 90 * time.Minute},
		{turn: 20 * time.Minute, check: 30 * time.Minute, want: 31 * time.Minute},
		{turn: 0, check: 30 * time.Minute, want: 31 * time.Minute},
	}
	for _, tt := range tests {
		if got := hubToolTimeout(cli.RunOptions{TimeCap: tt.turn, CheckTimeout: tt.check}); got != tt.want {
			t.Errorf("hubToolTimeout(turn %v, check %v) = %v, want %v", tt.turn, tt.check, got, tt.want)
		}
	}
}

// The conductor's check runner refuses the checks of a ticket the run has
// held for the operator, saying so.
func TestTheConductorRefusesTheChecksOfAHeldTicket(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	var got checkrun.Result
	err := withChecks(ctx, f.st, f.run.ID, runChecks{}, nil, func(ctx context.Context) error {
		appendBody(t, f.st, f.run.ID, checkrun.EventChecks,
			checkrun.Set{Dir: t.TempDir(), Checks: []checkrun.Check{{Name: "make test", Command: "echo ok"}}, Timeout: time.Minute})
		appendBody(t, f.st, f.run.ID, scheduler.EventHeldByOperator, scheduler.HoldAsked{By: "naresh", Reason: "wrong approach"})
		id := appendBody(t, f.st, f.run.ID, checkrun.EventRequested, checkrun.Request{Check: "make test", Agent: "builder-DEV-1", By: "builder"})
		got = awaitResult(ctx, t, f.st, f.run.ID, id)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Passed || !strings.Contains(got.Output, "naresh held DEV-1 with afm hold") {
		t.Errorf("result = %+v, want it refused for the operator's hold", got)
	}
}
