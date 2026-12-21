package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// seedWork gives the fixture's running run a ticket its plan holds back, a
// held one, a pull request waiting on CI, a resource sample with a running
// builder, and a stall in its activity.
func seedWork(t *testing.T, f *backendFixture) {
	t.Helper()
	ctx := context.Background()
	r := f.run.ID
	approveFixturePlan(t, f)
	for _, tk := range []store.Ticket{
		{RunID: r, Key: "DEV-40", State: scheduler.StateQueued, Waits: scheduler.BlockerWaitText([]string{"DEV-29"})},
		{RunID: r, Key: "DEV-41", State: scheduler.StateQueued, Waits: scheduler.ConflictWaitText("DEV-29", "the schema")},
		{RunID: r, Key: "DEV-42", State: scheduler.StateQueued},
		{RunID: r, Key: "DEV-32", State: scheduler.StateHeld, Waits: "waits for your decision on the schema"},
	} {
		if err := f.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.st.NotePRWaitRead(ctx, r, "DEV-31", 10, "sha", store.PRWaitCI, "CI runs on its head", store.PRRead{}); err != nil {
		t.Fatal(err)
	}
	sample, err := json.Marshal(resources.Sample{RunID: r,
		Machine: resources.Machine{MemoryTotalBytes: 16 * disk.GB, Usage: resources.Usage{MemoryBytes: 10 * disk.GB},
			Disk: &disk.Space{HostFree: 40 * disk.GB}},
		Tickets: []resources.TicketUsage{{Ticket: "DEV-29", Usage: resources.Usage{MemoryBytes: 2 * disk.GB}}},
		Agents:  []resources.AgentUsage{{Agent: "builder-DEV-29", Role: "builder", Ticket: "DEV-29"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []store.Event{
		{Kind: resources.EventSampled, Subject: "run", Body: string(sample)},
		stallEv(t, "DEV-29", scheduler.EventStalled, map[string]any{"reason": "no report twice"}),
	} {
		ev.RunID = r
		if _, err := f.st.AppendEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
}

func workTicket(t *testing.T, w api.Work, key string) api.WorkTicket {
	t.Helper()
	for _, x := range w.Tickets {
		if x.Key == key {
			return x
		}
	}
	t.Fatalf("no %s on the board: %+v", key, w.Tickets)
	return api.WorkTicket{}
}

// Each ticket says its stage and what it waits on, and why.
func TestWorkTicketsSayWhatTheyWaitOn(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	seedWork(t, f)
	w, err := f.b.Work(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ key, stage, waits, why string }{
		{"DEV-29", "building", "", ""},
		{"DEV-40", "queued", api.WaitPlan, "waits for its blocker DEV-29"},
		{"DEV-41", "queued", api.WaitPlan, scheduler.ConflictWaitText("DEV-29", "the schema")},
		{"DEV-42", "queued", api.WaitBuilder, "waits for a free builder"},
		{"DEV-32", "held", api.WaitYou, "waits for your decision on the schema"},
		{"DEV-31", "review", api.WaitCI, "CI runs on its head"},
		{"DEV-30", "done", "", ""},
	}
	for _, c := range cases {
		got := workTicket(t, w, c.key)
		if got.Stage != c.stage || got.Waits != c.waits || got.Why != c.why {
			t.Errorf("%s = stage %q waits %q why %q; want %q %q %q", c.key, got.Stage, got.Waits, got.Why, c.stage, c.waits, c.why)
		}
		if got.Run != f.run.ID || got.Epic != f.run.Epic {
			t.Errorf("%s run %d epic %q, want the fixture's", c.key, got.Run, got.Epic)
		}
		if len(got.Steps) == 0 || got.Steps[0].Step != api.StepPlan {
			t.Errorf("%s steps = %+v, want the plan first", c.key, got.Steps)
		}
	}
}

// The gauges count tickets building against the builder limit, the plan's
// holds with why, usage, memory free and disk; the running builder is an
// agent saying what it does; its stall is in the activity.
func TestWorkGaugesAgentsAndActivity(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	seedWork(t, f)
	w, err := f.b.Work(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Servers) != 1 {
		t.Fatalf("servers = %+v, want this one", w.Servers)
	}
	g := w.Servers[0].Gauges
	if g.Building != 1 || g.Builders < 1 || g.HeldApart != 2 || len(g.Holds) != 2 || g.Holds[0].Why == "" {
		t.Errorf("gauges = %+v; want 1 building, a limit, 2 held apart with why", g)
	}
	if g.MemoryTotal != 16*disk.GB || g.MemoryFree != 6*disk.GB || g.BuilderMemory != 2*disk.GB || g.DiskFree != 40*disk.GB {
		t.Errorf("memory and disk = %+v", g)
	}
	if len(w.Agents) != 1 || w.Agents[0].Role != "builder" || w.Agents[0].Ticket != "DEV-29" || w.Agents[0].Doing == "" {
		t.Errorf("agents = %+v, want the builder of DEV-29 saying what it does", w.Agents)
	}
	if len(w.Activity) == 0 || w.Activity[0].Ticket != "DEV-29" {
		t.Errorf("activity = %+v, want the stall first", w.Activity)
	}
}

// The running run counts what builds and what merged, and its epic has a
// card with progress.
func TestWorkRunsAndEpics(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	seedWork(t, f)
	w, err := f.b.Work(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var run *api.WorkRun
	for i := range w.Runs {
		if w.Runs[i].ID == f.run.ID {
			run = &w.Runs[i]
		}
	}
	if run == nil || run.State != store.RunRunning || run.Building != 1 || run.Merged != 1 {
		t.Errorf("runs = %+v, want the running run with 1 building and 1 merged", w.Runs)
	}
	if len(w.Epics) == 0 || w.Epics[0].Epic != f.run.Epic || w.Epics[0].Total == 0 {
		t.Errorf("epics = %+v, want the run's epic with its progress", w.Epics)
	}
}

// A planned run's tickets wait on the person for its plan's approval.
func TestWorkPlannedRunWaitsOnYou(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	r, err := f.st.CreateRun(ctx, store.Run{Epic: "E-2", StartedBy: "n", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-50", State: scheduler.StateQueued}); err != nil {
		t.Fatal(err)
	}
	savePlan(t, f.st, r)
	w, err := f.b.Work(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := workTicket(t, w, "DEV-50")
	if got.Stage != "planned" || got.Waits != api.WaitYou || got.Why != "its plan waits for your approval" {
		t.Errorf("DEV-50 = %+v, want planned, waiting on you for the plan", got)
	}
}

// A ticket its plan held for a person says the plan's reason, and the run's
// start is a line of activity.
func TestWorkHeldByThePlanSaysWhyAndRunStartIsActivity(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	r, err := f.st.CreateRun(ctx, store.Run{Epic: "E-3", StartedBy: "n", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-60"}}, nil)
	p.HeldTickets = []plan.HeldTicket{{Key: "DEV-60", Reason: "the architect could not classify it"}}
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SavePlan(ctx, r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	if err := f.st.ApprovePlan(ctx, r.ID, "n"); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-60", State: scheduler.StateHeld}); err != nil {
		t.Fatal(err)
	}
	w, err := f.b.Work(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := workTicket(t, w, "DEV-60")
	if got.Waits != api.WaitYou || got.Why != "waiting for a person: the architect could not classify it" {
		t.Errorf("DEV-60 = waits %q why %q, want the plan's hold", got.Waits, got.Why)
	}
	started := fmt.Sprintf("Run %d started", r.ID)
	if !slices.ContainsFunc(w.Activity, func(e api.WorkEvent) bool { return e.Run == r.ID && e.Text == started && e.Agent == "afm" }) {
		t.Errorf("activity = %+v, want %q", w.Activity, started)
	}
}

// A run that ended recently stays on the board, for where its time went.
func TestWorkKeepsRecentlyEndedRuns(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	w, err := f.b.Work(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range w.Runs {
		if r.Epic == "Old" && r.State == store.RunFinished {
			// The fixture's finished run started just now, so it is recent.
			return
		}
	}
	t.Errorf("runs = %+v, want the recently finished run kept", w.Runs)
}
