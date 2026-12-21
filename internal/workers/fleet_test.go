package workers

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// machine keeps a machine in state with two slots, serving main and
// building acme/a, and a run to lease its tickets in.
func (f fixture) machine(t *testing.T, name, state string) (store.Machine, int64) {
	t.Helper()
	ctx := context.Background()
	m, err := f.st.CreateMachine(ctx, store.Machine{
		Name: name, Owner: "ann", State: state, Servers: []string{"main"}, SlotsOffered: 2, SlotsAllowed: 2,
		ReposOffered: []string{"acme/a"}, ReposAllowed: []string{"acme/a"}, LastSeen: f.clock.t,
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.st.CreateRun(ctx, store.Run{Epic: "E", Repo: "acme/a", StartedBy: "ann", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	return m, run.ID
}

func (f fixture) lease(t *testing.T, m store.Machine, run int64, ticket string) store.MachineLease {
	t.Helper()
	l, err := f.st.GrantMachineLease(context.Background(), store.MachineLease{RunID: run, Ticket: ticket, MachineID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func rowOf(t *testing.T, rows []api.WorkerRow, name string) api.WorkerRow {
	t.Helper()
	i := slices.IndexFunc(rows, func(r api.WorkerRow) bool { return r.Name == name })
	if i < 0 {
		t.Fatalf("no row for %s in %+v", name, rows)
	}
	return rows[i]
}

// Each row says whether the machine is online, the slots in use, what it
// builds, and why it is or is not getting work. Machines that
// only asked or were declined are not rows; removed ones are.
func TestTheBoardSaysWhyEachMachineGetsWorkOrNot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	box, run := f.machine(t, "box", store.MachineOnline)
	f.lease(t, box, run, "DEV-1")
	full, run2 := f.machine(t, "full", store.MachineOnline)
	f.lease(t, full, run2, "DEV-2")
	f.lease(t, full, run2, "DEV-3")
	idle, _ := f.machine(t, "idle", store.MachineOnline)
	idle.Servers = []string{}
	if err := f.st.UpdateMachine(ctx, idle); err != nil {
		t.Fatal(err)
	}
	f.machine(t, "away", store.MachineOffline)
	f.machine(t, "rest", store.MachinePaused)
	f.machine(t, "gone", store.MachineRemoved)
	f.machine(t, "asker", store.MachineAsked)

	rows, err := f.svc.WorkerBoard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range rows {
		names = append(names, r.Name)
	}
	if !slices.Equal(names, []string{"away", "box", "full", "gone", "idle", "rest"}) {
		t.Errorf("rows = %v; want every machine that joined, by name", names)
	}
	for _, c := range []struct {
		name   string
		online bool
		busy   int
		takes  bool
		says   string
	}{
		{"box", true, 1, true, "1 of 2 slots free"},
		{"full", true, 2, false, "every slot is busy"},
		{"idle", true, 0, false, "serves no server"},
		{"away", false, 0, false, "offline"},
		{"rest", false, 0, false, "paused"},
		{"gone", false, 0, false, "removed"},
	} {
		r := rowOf(t, rows, c.name)
		if r.Online != c.online || r.SlotsBusy != c.busy || r.TakesWork != c.takes || !strings.Contains(r.Work, c.says) {
			t.Errorf("%s = online %v, busy %d, takes %v, %q; want %v, %d, %v, saying %q", c.name, r.Online, r.SlotsBusy, r.TakesWork, r.Work, c.online, c.busy, c.takes, c.says)
		}
	}
	if b := rowOf(t, rows, "box").Building; len(b) != 1 || b[0].Ticket != "DEV-1" || b[0].Run != run {
		t.Errorf("box builds %+v; want DEV-1", b)
	}
}

// Pause takes a machine's work back at once; Resume puts it back as it
// was. Each is in its history, by whom.
func TestPauseTakesWorkBackAndResumeRestores(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	box, run := f.machine(t, "box", store.MachineOnline)
	l := f.lease(t, box, run, "DEV-1")

	row, err := f.svc.PauseWorker(ctx, "box", api.WorkerHold{By: "ann", Why: "lunch"})
	if err != nil {
		t.Fatalf("PauseWorker: %v", err)
	}
	if row.State != store.MachinePaused || row.TakesWork || len(row.Building) != 0 {
		t.Errorf("paused row = %+v; want paused, holding nothing", row)
	}
	got, err := f.st.GetMachineLease(ctx, l.ID)
	if err != nil || got.RevokedAt.IsZero() {
		t.Errorf("lease = %+v, %v; want it taken back", got, err)
	}
	if _, err := f.svc.PauseWorker(ctx, "box", api.WorkerHold{By: "ann"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("pausing a paused machine = %v; want ErrConflict", err)
	}
	row, err = f.svc.ResumeWorker(ctx, "box", api.WorkerHold{By: "bob"})
	if err != nil {
		t.Fatalf("ResumeWorker: %v", err)
	}
	if row.State != store.MachineOnline {
		t.Errorf("resumed state = %q; want online, as before the pause", row.State)
	}
	whats := history(t, row.History)
	if !slices.Contains(whats, "paused by ann") || !slices.Contains(whats, "resumed by bob") {
		t.Errorf("history = %v; want the pause and resume, by whom", whats)
	}
	if _, err := f.svc.ResumeWorker(ctx, "box", api.WorkerHold{}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("resuming a working machine = %v; want ErrConflict", err)
	}
	if _, err := f.svc.PauseWorker(ctx, "nobody", api.WorkerHold{}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("pausing no machine = %v; want ErrNotFound", err)
	}
}

func history(t *testing.T, h []api.WorkerEvent) []string {
	t.Helper()
	var out []string
	for _, e := range h {
		out = append(out, e.What+" by "+e.By)
	}
	return out
}

// Drain lets running work finish, then the machine is paused; one with no
// work pauses at once.
func TestDrainFinishesRunningWorkThenPauses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	box, run := f.machine(t, "box", store.MachineOnline)
	l := f.lease(t, box, run, "DEV-1")

	row, err := f.svc.DrainWorker(ctx, "box", api.WorkerHold{By: "ann"})
	if err != nil {
		t.Fatalf("DrainWorker: %v", err)
	}
	if row.State != store.MachineDraining || len(row.Building) != 1 || row.TakesWork || !strings.Contains(row.Work, "draining") {
		t.Errorf("draining row = %+v; want draining, still building DEV-1, taking no new work", row)
	}
	// Its work finishes.
	if err := f.st.RevokeMachineLease(ctx, l.ID, "built"); err != nil {
		t.Fatal(err)
	}
	rows, err := f.svc.WorkerBoard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if r := rowOf(t, rows, "box"); r.State != store.MachinePaused || !slices.Contains(history(t, r.History), "drained by afm") {
		t.Errorf("after its work finished = %+v; want paused, drained in its history", r)
	}
	f.machine(t, "free", store.MachineOnline)
	row, err = f.svc.DrainWorker(ctx, "free", api.WorkerHold{By: "ann"})
	if err != nil || row.State != store.MachinePaused {
		t.Errorf("draining a machine with no work = %+v, %v; want paused at once", row.State, err)
	}
}

// Remove first says what it affects: the tickets that come back.
func TestRemoveImpactNamesTheTicketsThatComeBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	box, run := f.machine(t, "box", store.MachineOnline)
	f.lease(t, box, run, "DEV-1")
	imp, err := f.svc.RemoveImpact(ctx, "box")
	if err != nil {
		t.Fatal(err)
	}
	if len(imp.Tickets) != 1 || imp.Tickets[0].Ticket != "DEV-1" || !strings.Contains(imp.Says, "DEV-1") {
		t.Errorf("impact = %+v; want DEV-1 named", imp)
	}
	f.machine(t, "free", store.MachineOnline)
	imp, err = f.svc.RemoveImpact(ctx, "free")
	if err != nil || len(imp.Tickets) != 0 || !strings.Contains(imp.Says, "holds no ticket") {
		t.Errorf("impact of a free machine = %+v, %v", imp, err)
	}
}

// A machine's panel has its row, its figures of the last day for the
// charts, and its timings.
func TestThePanelHasFiguresAndTimings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	box, run := f.machine(t, "box", store.MachineOnline)
	for i, at := range []time.Time{f.clock.t.Add(-48 * time.Hour), f.clock.t.Add(-time.Hour), f.clock.t.Add(-time.Minute)} {
		if _, err := f.st.AddMachineFigures(ctx, store.MachineFigures{MachineID: box.ID, At: at, SlotsBusy: i, Load: float64(i), MemoryFreeMB: 1000 * i}); err != nil {
			t.Fatal(err)
		}
	}
	f.steps(t, run, "DEV-1", "box", 10*time.Minute)
	p, err := f.svc.WorkerPanel(ctx, "box")
	if err != nil {
		t.Fatal(err)
	}
	if p.Row.Name != "box" || len(p.Figures) != 2 || p.Figures[1].SlotsBusy != 2 {
		t.Errorf("panel = %+v; want box with its last day's two readings", p)
	}
	if len(p.Timings.Tickets) != 1 || p.Timings.Tickets[0].Ticket != "DEV-1" {
		t.Errorf("panel timings = %+v", p.Timings)
	}
	if _, err := f.svc.WorkerPanel(ctx, "nobody"); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("panel of no machine = %v; want ErrNotFound", err)
	}
}
