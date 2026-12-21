package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The gate names a ticket's stack from afm's stack events: the same name
// while the stack stays up or is only stopped, a new one once it is removed
// and comes up again, and none while it is down.
func TestTheGateNamesTheTicketsStackFromItsEvents(t *testing.T) {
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
	health := func(h string) {
		t.Helper()
		body, err := json.Marshal(sandbox.StackStatus{Project: "afm35-xy-4817", Health: h})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.AppendEvent(ctx, store.Event{RunID: run.ID, Kind: sandbox.EventStack, Subject: "XY-4817", Body: string(body)}); err != nil {
			t.Fatal(err)
		}
	}
	cfg := gateConfig(cli.RunOptions{StackChecks: []string{"afm-dp-setup"}}, nil, st, run.ID, nil)
	if cfg.Stack == nil {
		t.Fatal("the gate has no way to name the ticket's stack")
	}
	if got := cfg.Stack(ctx, "XY-4817"); got != "" {
		t.Errorf("stack before any came up = %q, want none", got)
	}
	health(sandbox.HealthHealthy)
	first := cfg.Stack(ctx, "XY-4817")
	if first == "" {
		t.Fatal("a stack that came up has no name")
	}
	health(sandbox.HealthStopped)
	health(sandbox.HealthHealthy)
	if got := cfg.Stack(ctx, "XY-4817"); got != first {
		t.Errorf("stack stopped and started = %q, want still %q: its volumes were kept", got, first)
	}
	health(sandbox.HealthRemoved)
	if got := cfg.Stack(ctx, "XY-4817"); got != "" {
		t.Errorf("removed stack = %q, want none", got)
	}
	health(sandbox.HealthHealthy)
	if got := cfg.Stack(ctx, "XY-4817"); got == "" || got == first {
		t.Errorf("recreated stack = %q, want a name other than %q", got, first)
	}
	if got := cfg.Stack(ctx, "XY-1"); got != "" {
		t.Errorf("another ticket's stack = %q, want none", got)
	}
}

// The checks a pack recipe names as setup checks reach the gate as checks
// that prepare the stack; the rest do not.
func TestARecipesSetupChecksPrepareTheStack(t *testing.T) {
	t.Parallel()
	o, _, _ := withRecipe(cli.RunOptions{GitHubRepo: "o/r"}, pack.Pack{Stacks: []pack.Recipe{{Repo: "o/r",
		Checks: []string{"afm-dp-setup", "afm-dp-targeted"}, SetupChecks: []string{"afm-dp-setup"}}}})
	got := gateConfig(o, nil, nil, 0, nil).StackChecks
	want := []review.Check{{Name: "in-stack: afm-dp-setup", Command: "afm-dp-setup", PreparesStack: true},
		{Name: "in-stack: afm-dp-targeted", Command: "afm-dp-targeted"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("stack checks = %+v, want %+v", got, want)
	}
	// The sandbox runs them as each stack comes up, before anything else.
	o.Compose, o.StackImage = []string{"c.yaml"}, "runner:1"
	if s := stackFrom(o); s == nil || len(s.SetupChecks) != 1 || s.SetupChecks[0] != "afm-dp-setup" {
		t.Errorf("stack = %+v, want its setup check afm-dp-setup", s)
	}
	if lo := runAsLane(o); len(lo.StackSetupChecks) != 0 {
		t.Errorf("a lane kept the run's setup checks %q", lo.StackSetupChecks)
	}
}
