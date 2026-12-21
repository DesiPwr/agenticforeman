package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A gate check's start and end keep the ticket in its checks; a builder's
// run_check ending hands it back to its build.
func TestGateCheckEventsKeepTheTicketInItsChecks(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		kind, body, want string
	}{
		{checkrun.EventStarted, `{"name":"make test"}`, api.StepChecks},
		{checkrun.EventFinished, `{"name":"make test","by":"gate"}`, api.StepChecks},
		{checkrun.EventFinished, `{"request":3,"name":"make test","by":"builder"}`, api.StepBuild},
	} {
		m, ok := eventMarker(pev(1, tt.kind, "DEV-1", tt.body))
		if !ok || m.step != tt.want {
			t.Errorf("%s %s: step %q, %v; want %q", tt.kind, tt.body, m.step, ok, tt.want)
		}
	}
}

// The gate reads each check's last result from the run, where run_check's
// runner and the gate itself record them, so it can reuse one that holds.
func TestTheGateReadsAChecksLastResultFromTheRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(checkrun.Result{Request: 9, Name: "make test", Command: "make test", By: "builder", Passed: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendEvent(ctx, store.Event{RunID: run.ID, Kind: checkrun.EventFinished, Subject: "DEV-2", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
	cfg := gateConfig(cli.RunOptions{Checks: []string{"make test"}}, nil, st, run.ID, nil)
	if cfg.LastResult == nil {
		t.Fatal("the gate has no way to read a check's last result")
	}
	if res, ok := cfg.LastResult(ctx, "DEV-2", "make test"); !ok || res.Request != 9 || !res.Passed {
		t.Errorf("last result = %+v, %v; want request 9's pass", res, ok)
	}
	if _, ok := cfg.LastResult(ctx, "DEV-3", "make test"); ok {
		t.Error("another ticket's result was given")
	}
}
