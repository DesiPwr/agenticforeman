package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A worker's approved hours are read as approval checks
// them, so day lists, several windows and spans past midnight hold it
// only outside them, and its hours end where the span it is in ends.
func TestAWorkersApprovedHoursReadAsApprovalReadsThem(t *testing.T) {
	t.Parallel()
	mon := func(h, m int) time.Time { return time.Date(2026, 12, 14, h, m, 0, 0, time.UTC) } // a Monday
	for _, tt := range []struct {
		name, hours string
		now, end    time.Time
		held        string
	}{
		{"a day list", "Mon,Wed 08:00-12:00", mon(11, 0), mon(12, 0), ""},
		{"several windows", "Sat 10:00-14:00; Mon-Fri 09:00-18:00", mon(17, 0), mon(18, 0), ""},
		{"a span past midnight", "22:00-06:00", mon(23, 0), mon(30, 0), ""},
		{"outside a span past midnight", "22:00-06:00", mon(12, 0), time.Time{}, "outside its hours"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := workerCandidate(store.Machine{Name: "w", SlotsAllowed: 2, HoursAllowed: tt.hours}, calmReport("w", tt.now, 4), "o/r", tt.now)
			if !strings.Contains(c.Held, tt.held) || (tt.held == "" && c.Held != "") || !c.HoursEnd.Equal(tt.end) {
				t.Errorf("held %q, hours end %v; want held %q, end %v", c.Held, c.HoursEnd, tt.held, tt.end)
			}
		})
	}
}

// The conductor and each online worker serving the run are
// candidates, each worker with its slots, checks and hours.
func TestTheMachinePoolOffersOnlineWorkers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	now := time.Date(2026, 12, 14, 17, 50, 0, 0, time.UTC)
	ok := machineIn(t, f.st, "ok", store.MachineOnline, 2)
	ok.ReposAllowed = []string{"o/r"}
	if err := f.st.UpdateMachine(ctx, ok); err != nil {
		t.Fatal(err)
	}
	late := machineIn(t, f.st, "late", store.MachineOnline, 2)
	late.HoursAllowed = "Mon-Fri 09:00-18:00"
	if err := f.st.UpdateMachine(ctx, late); err != nil {
		t.Fatal(err)
	}
	other := machineIn(t, f.st, "other-repo", store.MachineOnline, 2)
	other.ReposAllowed = []string{"o/elsewhere"}
	if err := f.st.UpdateMachine(ctx, other); err != nil {
		t.Fatal(err)
	}
	machineIn(t, f.st, "offline", store.MachineOffline, 2)
	machineServing(t, f.st, "elsewhere", "other")
	for _, name := range []string{"ok", "late", "other-repo", "offline", "elsewhere"} {
		r := calmReport(name, now, 4)
		r.SlotsBusy = 1
		report(t, f.b, r)
	}
	pool := machinePool{st: f.st, repo: "o/r", server: unnamedServer, now: func() time.Time { return now }}
	need, cands, err := pool.Candidates(ctx, tracker.Ticket{Key: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	if need.Repo != "o/r" || need.Expected <= 0 {
		t.Errorf("need = %+v", need)
	}
	by := map[string]scheduler.Candidate{}
	for _, c := range cands {
		by[c.Machine] = c
	}
	if len(cands) != 4 {
		t.Fatalf("candidates = %+v; want the conductor and the three online workers serving this server", cands)
	}
	if c := by["ok"]; c.FreeSlots != 1 || c.Held != "" || c.FreeMemoryMB != 16384 || c.RoundTripMS != 15 {
		t.Errorf("ok = %+v; want 1 free slot (2 approved less 1 busy) and its figures", c)
	}
	if c := by["late"]; !c.HoursEnd.Equal(time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)) {
		t.Errorf("late's hours end %v; want 18:00", c.HoursEnd)
	}
	if c := by["other-repo"]; !strings.Contains(c.Held, "o/r") {
		t.Errorf("other-repo held %q; want it not allowed o/r", c.Held)
	}
	p, _, err := scheduler.Score(now, need, cands)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Why, "late was ruled out: its hours end in 10 minutes") {
		t.Errorf("why = %q; want late ruled out by its hours", p.Why)
	}
}

// Every figure placement scores is filled from real
// records, not only in Score's own test: the conductor's own room, the
// connectors the review needs and each machine's (the conductor's added
// servers, a worker's from its join checks), a warm repo and built
// images, and each machine's past tickets of the repo, from where they
// were placed and how they ended.
func TestTheMachinePoolFillsEveryFigurePlacementScores(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	joinedWorker(t, f, "warm", now, "linear")
	joinedWorker(t, f, "flaky", now, "linear")
	joinedWorker(t, f, "bare", now)
	pool := machinePool{st: f.st, repo: "o/r", server: unnamedServer, now: func() time.Time { return now }, stack: true,
		room: func(context.Context) capacity.Room {
			return capacity.Room{FreeMemoryMB: 12288, DockerRoomMB: 6144, CPUIdle: 55, Usage: 0.25}
		},
		connectors: reviewConnectors{needs: []string{"linear"}, has: []string{"linear"}}}
	// The fixture's own tickets of o/r were never placed: the conductor
	// built them.
	_, before, err := pool.Candidates(ctx, tracker.Ticket{Key: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	conductorDone := before[0].Done
	// Past tickets of o/r: two built on warm, two stalled on flaky, one
	// built before placement was recorded, which the conductor built.
	pastTicket(t, f, "P-1", scheduler.StateReview, "warm")
	pastTicket(t, f, "P-2", scheduler.StateDone, "warm")
	pastTicket(t, f, "P-3", scheduler.StateStalled, "flaky")
	pastTicket(t, f, "P-4", scheduler.StateStalled, "flaky")
	pastTicket(t, f, "P-5", scheduler.StateDone, "")
	need, cands, err := pool.Candidates(ctx, tracker.Ticket{Key: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(need.Connectors, []string{"linear"}) {
		t.Errorf("need connectors %v; want the review's linear", need.Connectors)
	}
	by := map[string]scheduler.Candidate{}
	for _, c := range cands {
		by[c.Machine] = c
	}
	if c := by[scheduler.Conductor]; c.FreeMemoryMB != 12288 || c.DockerRoomMB != 6144 || c.CPUIdle != 55 || c.Usage != 0.25 ||
		!slices.Equal(c.Connectors, []string{"linear"}) || !c.Warm || c.Done != conductorDone+1 {
		t.Errorf("conductor = %+v; want its own room, connectors, warm repo and its one past ticket", c)
	}
	if c := by["warm"]; !c.Warm || !c.ImagesBuilt || c.Done != 2 || c.Failed != 0 || !slices.Equal(c.Connectors, []string{"linear"}) {
		t.Errorf("warm = %+v; want its repo warm and images built from its two built tickets, and its connectors", c)
	}
	if c := by["flaky"]; !c.Warm || c.ImagesBuilt || c.Failed != 2 {
		t.Errorf("flaky = %+v; want cloned, no images known built, two failures", c)
	}
	_, ranked, err := scheduler.Score(now, need, cands)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(ranked, func(r scheduler.Ranked) bool { return r.Machine == "bare" }); !strings.Contains(ranked[i].Out, "lacks the linear connector") {
		t.Errorf("bare out %q; want it ruled out for the missing connector", ranked[i].Out)
	}
	if ranked[0].Machine == "flaky" {
		t.Errorf("flaky ranked first: %+v", ranked)
	}
}

// machineServing is an online worker of 2 slots serving only servers.
func machineServing(t *testing.T, st *store.Store, name string, servers ...string) {
	t.Helper()
	if _, err := st.CreateMachine(context.Background(), store.Machine{Name: name, Owner: "ann", State: store.MachineOnline,
		SlotsOffered: 2, SlotsAllowed: 2, Servers: servers}); err != nil {
		t.Fatal(err)
	}
}

// joinedWorker is an online worker that joined with connectors and
// reported calm figures at now.
func joinedWorker(t *testing.T, f *backendFixture, name string, now time.Time, connectors ...string) {
	t.Helper()
	m := machineIn(t, f.st, name, store.MachineOnline, 2)
	facts, err := json.Marshal(map[string]any{"connectors": append([]string{}, connectors...)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AddMachineJoin(context.Background(), store.MachineJoin{MachineID: m.ID, RequestID: "req-" + name, PublicKey: "k",
		Request: "{}", Facts: string(facts), Recommendation: "{}"}); err != nil {
		t.Fatal(err)
	}
	report(t, f.b, calmReport(name, now, 4))
}

// pastTicket is a ticket of the fixture's run in state, placed on machine,
// never placed when machine is "".
func pastTicket(t *testing.T, f *backendFixture, key, state, machine string) {
	t.Helper()
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: key, State: state}); err != nil {
		t.Fatal(err)
	}
	if machine == "" {
		return
	}
	body, err := json.Marshal(scheduler.Placed{Machine: machine})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventPlaced, Subject: key, Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// A run's pool reads the conductor by its capacity gate,
// needs the servers the pack's gate_tools name, and gives the conductor
// those of them the operator added; a repo with a stack has images to
// build.
func TestARunsMachinePoolIsBuiltFromItsOptions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	config, repo := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(config, ".claude.json"), []byte(`{"mcpServers":{"linear":{"command":"linear-mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string { return map[string]string{"CLAUDE_CONFIG_DIR": config}[k] }
	o := cli.RunOptions{Repo: repo, GitHubRepo: "o/r", Compose: []string{"compose.yaml"}, GateSkill: "team:review",
		GateTools: []string{"mcp__linear__get_issue", "mcp__jira__get_issue", "Bash(go test *)"}}
	gate := &capacity.Gate{Machine: fixedMachine{capacity.Machine{FreeMemory: 8 << 30, CPUIdle: 40}}}
	pool := runMachinePool(f.st, o, gate, env, "", nil)
	if !pool.stack || pool.repo != "o/r" || pool.server != unnamedServer {
		t.Errorf("pool = %+v; want o/r with a stack, for the unnamed server", pool)
	}
	o.Server = "team"
	if p := runMachinePool(f.st, o, gate, env, "", nil); p.server != "team" {
		t.Errorf("pool server %q; want team, the run's server", p.server)
	}
	o.Server = ""
	if !slices.Equal(pool.connectors.needs, []string{"jira", "linear"}) || !slices.Equal(pool.connectors.has, []string{"linear"}) {
		t.Errorf("connectors = %+v; want jira and linear needed, linear added", pool.connectors)
	}
	if pool.room == nil {
		t.Fatal("no room reader; want the gate's")
	}
	if r := pool.room(ctx); r.FreeMemoryMB != 8<<10 || r.CPUIdle != 40 {
		t.Errorf("room = %+v; want the gate's reading", r)
	}
	o.GateSkill = ""
	if p := runMachinePool(f.st, o, nil, env, "", nil); len(p.connectors.needs) != 0 || p.room != nil {
		t.Errorf("pool with no gate skill and no gate = %+v; want no connectors needed and no room reader", p)
	}
}

type fixedMachine struct{ m capacity.Machine }

func (f fixedMachine) Read(context.Context) (capacity.Machine, error) { return f.m, nil }

// A machine's past speed for a repo is its tickets' time from
// start to pull request, those of other repos and the unfinished aside.
func TestPastSpeedIsTheTimeToAPullRequest(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	placed := func(state, machine string, minutes int) store.PlacedTicket {
		p := store.PlacedTicket{Ticket: store.Ticket{State: state, StartedAt: start}}
		if minutes > 0 {
			p.PROpenedAt = start.Add(time.Duration(minutes) * time.Minute)
		}
		if machine != "" {
			p.Placed = `{"machine":"` + machine + `"}`
		}
		return p
	}
	got := pastByMachine([]store.PlacedTicket{
		placed(scheduler.StateReview, "ann", 30), placed(scheduler.StateDone, "ann", 50),
		placed(scheduler.StateStalled, "ann", 0), placed(scheduler.StateDone, "", 20), placed(scheduler.StateDone, "bob", 0),
	})
	if a := got["ann"]; a.done != 2 || a.failed != 1 || a.avgMinutes() != 40 {
		t.Errorf("ann = %+v (avg %v); want 2 built at 40 minutes on average, 1 failed", a, a.avgMinutes())
	}
	if c := got[scheduler.Conductor]; c.done != 1 || c.avgMinutes() != 20 {
		t.Errorf("conductor = %+v; want the unplaced ticket", c)
	}
	if b := got["bob"]; b.done != 1 || b.avgMinutes() != 0 {
		t.Errorf("bob = %+v; want a build with no known time counted, its speed unknown", b)
	}
}

// A ticket's reason for its machine shows in Work, the latest
// placement winning.
func TestWorkShowsWhereATicketBuildsAndWhy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	for _, p := range []scheduler.Placed{
		{Machine: "ann-mbp", Why: "ann-mbp builds it: 2 free slots"},
		{Machine: scheduler.Conductor, Why: "conductor builds it: its repo is already cloned"},
	} {
		body, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventPlaced, Subject: "DEV-29", Body: string(body)}); err != nil {
			t.Fatal(err)
		}
	}
	w, err := f.b.Work(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := workTicket(t, w, "DEV-29")
	if got.Machine != scheduler.Conductor || got.PlacedWhy != "conductor builds it: its repo is already cloned" {
		t.Errorf("DEV-29 machine %q, why %q; want the latest placement", got.Machine, got.PlacedWhy)
	}
	if other := workTicket(t, w, "DEV-28"); other.Machine != "" || other.PlacedWhy != "" {
		t.Errorf("DEV-28 placed %+v with no placement", other)
	}
}

// A worker's busy slots are its live leases when they outnumber
// its last report, so tickets placed between two reports spread over the
// workers instead of all going to the one that reported idle.
func TestTheMachinePoolCountsLiveLeasesAsBusy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	now := time.Date(2026, 12, 14, 11, 0, 0, 0, time.UTC)
	a := machineIn(t, f.st, "a", store.MachineOnline, 3)
	machineIn(t, f.st, "b", store.MachineOnline, 3)
	for _, name := range []string{"a", "b"} {
		r := calmReport(name, now, 4)
		if name == "a" {
			r.MemoryFreeMB *= 2 // a is the roomier, so it alone would win
		}
		report(t, f.b, r)
	}
	for _, key := range []string{"DEV-1", "DEV-2"} {
		if _, err := f.st.GrantMachineLease(ctx, store.MachineLease{RunID: f.run.ID, Ticket: key, MachineID: a.ID}); err != nil {
			t.Fatal(err)
		}
	}
	pool := machinePool{st: f.st, repo: "o/r", server: unnamedServer, now: func() time.Time { return now }}
	need, cands, err := pool.Candidates(ctx, tracker.Ticket{Key: "DEV-3"})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(cands, func(c scheduler.Candidate) bool { return c.Machine == "a" })
	if i < 0 || cands[i].Busy != 2 || cands[i].FreeSlots != 1 {
		t.Fatalf("a = %+v; want 2 busy by its leases and 1 free of its 3", cands)
	}
	workers := slices.DeleteFunc(slices.Clone(cands), func(c scheduler.Candidate) bool { return c.Machine == scheduler.Conductor })
	p, _, err := scheduler.Score(now, need, workers)
	if err != nil {
		t.Fatal(err)
	}
	if p.Machine != "b" || !strings.Contains(p.Why, "the runner-up was a") || !strings.Contains(p.Why, "2 tickets building") {
		t.Errorf("placed on %s: %q; want b, a the runner-up with 2 tickets building", p.Machine, p.Why)
	}
}
