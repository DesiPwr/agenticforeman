package scheduler

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// usageMachines are the conductor and roomy workers whose plan usage a test
// changes as the run goes, and the server's plan usage limit.
type usageMachines struct {
	mu    sync.Mutex
	limit float64
	usage map[string]float64
}

func newUsageMachines(limit float64, usage map[string]float64) *usageMachines {
	return &usageMachines{limit: limit, usage: usage}
}

func (u *usageMachines) set(machine string, v float64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.usage[machine] = v
}

func (u *usageMachines) Candidates(context.Context, tracker.Ticket) (Need, []Candidate, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	cands := []Candidate{{Machine: Conductor, FreeSlots: 1, Warm: true, CPUIdle: -1, Usage: u.usage[Conductor]}}
	for _, m := range slices.Sorted(maps.Keys(u.usage)) {
		if m == Conductor {
			continue
		}
		c := roomy(m)
		c.FreeSlots, c.Usage = 99, u.usage[m]
		cands = append(cands, c)
	}
	return Need{Repo: "acme/web", UsageLimit: u.limit}, cands, nil
}

// The plan usage limit is a setting placement reads, not a fixed
// 80%. A warm conductor at 75% takes the ticket under a 90% limit and is
// ruled out under a 70% one, which sends the ticket to the worker; with no
// limit given the default is 80%.
func TestTheUsageLimitSettingChangesPlacement(t *testing.T) {
	t.Parallel()
	conductor := roomy(Conductor)
	conductor.Warm, conductor.ImagesBuilt, conductor.Usage = true, true, 0.75
	worker := roomy("ann-mbp")
	for _, tt := range []struct {
		limit float64
		want  string
	}{{0.9, Conductor}, {0.7, "ann-mbp"}, {0, Conductor}} {
		p, ranked, err := Score(scoreNow, Need{Repo: "acme/web", UsageLimit: tt.limit}, []Candidate{conductor, worker})
		if err != nil {
			t.Fatalf("limit %v: %v", tt.limit, err)
		}
		if p.Machine != tt.want {
			t.Errorf("limit %v placed on %s, want %s: %s", tt.limit, p.Machine, tt.want, p.Why)
		}
		if tt.want != Conductor {
			i := slices.IndexFunc(ranked, func(r Ranked) bool { return r.Machine == Conductor })
			if out := ranked[i].Out; !strings.Contains(out, "75%") || !strings.Contains(out, "70%") {
				t.Errorf("limit %v: the conductor was ruled out as %q, want its 75%% against the 70%% limit", tt.limit, out)
			}
		}
	}
}

// A new ticket goes to the machine under the limit when the
// conductor, which would otherwise win, is over it.
func TestANewTicketGoesToTheMachineUnderTheUsageLimit(t *testing.T) {
	t.Parallel()
	r, fw := workerRig(t, 1, map[string]int{"ann-mbp": 1})
	r.placement = Scored{Machines: newUsageMachines(0.7, map[string]float64{Conductor: 0.75, "ann-mbp": 0.3})}
	done := runAsync(context.Background(), r.scheduler(t, 1))
	if key := workerStarted(t, fw); key != "DEV-1" {
		t.Fatalf("worker started %s, want DEV-1", key)
	}
	close(fw.release)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := fw.on("DEV-1"); got != "ann-mbp" {
		t.Errorf("DEV-1 built on %q, want ann-mbp", got)
	}
}

// With every machine at or over the limit a new ticket waits, the
// ticket saying it waits on plan usage with each machine's figure, and the
// run goes on: once a machine falls under the limit the ticket builds there.
func TestWithEveryMachineOverTheUsageLimitTheTicketWaitsAndTheRunGoesOn(t *testing.T) {
	t.Parallel()
	r, fw := workerRig(t, 1, map[string]int{"ann-mbp": 1})
	m := newUsageMachines(0.8, map[string]float64{Conductor: 0.85, "ann-mbp": 0.9})
	r.placement = Scored{Machines: m}
	done := runAsync(context.Background(), r.scheduler(t, 1))
	want := "waits on plan usage: every machine is at or over the 80% limit (conductor 85%, ann-mbp 90%)"
	waitForTicket(t, r, "DEV-1", StateQueued, want)
	passes(t, r, 2)
	if got := fw.on("DEV-1"); got != "" {
		t.Fatalf("DEV-1 built on %s with every machine over the limit", got)
	}
	select {
	case err := <-done:
		t.Fatalf("the run ended while its ticket waited on plan usage: %v", err)
	default:
	}
	m.set("ann-mbp", 0.4)
	if key := workerStarted(t, fw); key != "DEV-1" {
		t.Fatalf("worker started %s, want DEV-1", key)
	}
	close(fw.release)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// usageMoveRig is a run with DEV-1's pull request 5 open on afm/dev-1,
// waiting in review, its turns run on the conductor, and a worker ann-mbp
// with a free slot; m sets each machine's plan usage.
func usageMoveRig(t *testing.T, usage map[string]float64) (*rig, *Scheduler, *loop, *orderedWorkers, *usageMachines) {
	t.Helper()
	r, fw := workerRig(t, 2, map[string]int{"ann-mbp": 1})
	m := newUsageMachines(0.8, usage)
	r.placement = Scored{Machines: m}
	w := &orderedWorkers{fakeWorkers: fw, orders: map[string]WorkOrder{}}
	r.workers = w
	s := r.scheduler(t, 2)
	if err := r.store.SaveTicket(context.Background(), store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateReview, Branch: "afm/dev-1", PR: 5}); err != nil {
		t.Fatal(err)
	}
	l := newLoop()
	l.waiting["DEV-1"] = waitingPR{pr: 5, t: tracker.Ticket{Key: "DEV-1", Title: "Widgets"}, sb: sandbox.Sandbox{Key: "DEV-1", Branch: "afm/dev-1"}, attempt: 1}
	return r, s, l, w, m
}

// A review fix round stays on the conductor while it is under the
// limit, and once the conductor crosses it the turn moves to the worker
// under it, building on the ticket's pushed branch toward its open pull
// request. The move is recorded on the ticket with both machines' figures.
func TestAReviewTurnMovesWhenItsMachineCrossesTheUsageLimit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, l, w, m := usageMoveRig(t, map[string]float64{Conductor: 0.5, "ann-mbp": 0.2})
	if !s.mayFix(ctx, l, "DEV-1") {
		t.Fatalf("the review fix round waits (%q) on a conductor under the limit", l.awaiting["DEV-1"])
	}
	if got := w.on("DEV-1"); got != "" {
		t.Fatalf("the turn moved to %s while the conductor was under the limit", got)
	}

	m.set(Conductor, 0.85)
	if s.mayFix(ctx, l, "DEV-1") {
		t.Fatal("the review fix round may start on a conductor over the limit")
	}
	if _, ok := l.waiting["DEV-1"]; ok || !l.inflight["DEV-1"] {
		t.Fatalf("DEV-1 still waits in review (%v) or is not in flight (%v) after its turn moved", ok, l.inflight["DEV-1"])
	}
	if key := workerStarted(t, w.fakeWorkers); key != "DEV-1" {
		t.Fatalf("worker started %s, want DEV-1", key)
	}
	close(w.release)
	res := <-l.results
	if res.err != nil || res.pr == nil {
		t.Fatalf("the moved turn ended %+v, want its pull request", res)
	}
	if got := w.on("DEV-1"); got != "ann-mbp" {
		t.Errorf("the turn ran on %q, want ann-mbp", got)
	}
	checkMovedTurn(t, r, w)
}

// checkMovedTurn checks DEV-1's review fix round moved to ann-mbp on its
// pushed branch and pull request 5, its builder told which turn it is, and
// the move recorded with the conductor's 85% and ann-mbp's 20% under 80%.
func checkMovedTurn(t *testing.T, r *rig, w *orderedWorkers) {
	t.Helper()
	ctx := context.Background()
	w.mu.Lock()
	e := w.orders["DEV-1"].Earlier
	w.mu.Unlock()
	if e == nil || e.Branch != "afm/dev-1" || e.PR != 5 {
		t.Fatalf("earlier work = %+v, want branch afm/dev-1 and pull request 5", e)
	}
	if b := w.orders["DEV-1"].Brief("DEV-1", e.Branch, ""); !strings.Contains(b, "review") {
		t.Errorf("the worker's brief does not say the turn is the review's:\n%s", b)
	}
	evs, err := r.store.ListSubjectEvents(ctx, r.runID, "DEV-1", EventUsageMoved)
	if err != nil || len(evs) != 1 {
		t.Fatalf("usage moves = %v (%v), want one", evs, err)
	}
	var mv UsageMoved
	if err := json.Unmarshal([]byte(evs[0].Body), &mv); err != nil {
		t.Fatal(err)
	}
	if mv.From != Conductor || mv.To != "ann-mbp" || mv.FromUsage != 0.85 || mv.ToUsage != 0.2 || mv.Limit != 0.8 {
		t.Errorf("usage move = %+v, want conductor 85%% to ann-mbp 20%% under 80%%", mv)
	}
	for _, want := range []string{"conductor", "85%", "ann-mbp", "20%", "80%"} {
		if !strings.Contains(mv.Why, want) {
			t.Errorf("usage move says %q, lacking %q", mv.Why, want)
		}
	}
}

// A CI fix round, with every machine at or over the limit, waits
// rather than fails, saying so with each machine's figure; the pull request
// keeps waiting in review and the run is not stopped.
func TestATurnWaitsWhenEveryMachineIsOverTheUsageLimit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, l, w, _ := usageMoveRig(t, map[string]float64{Conductor: 0.85, "ann-mbp": 0.9})
	if s.mayFixCI(ctx, l, "DEV-1") {
		t.Fatal("the CI fix round may start with every machine over the limit")
	}
	want := CIFixWaits + ": waits on plan usage: every machine is at or over the 80% limit (conductor 85%, ann-mbp 90%)"
	if got := r.ticket(t, "DEV-1").Waits; got != want {
		t.Errorf("DEV-1 waits %q, want %q", got, want)
	}
	if _, ok := l.waiting["DEV-1"]; !ok {
		t.Error("DEV-1 no longer waits in review")
	}
	if l.stopErr != nil {
		t.Errorf("the run stopped: %v", l.stopErr)
	}
	if got := w.on("DEV-1"); got != "" {
		t.Errorf("the turn moved to %s with every machine over the limit", got)
	}
}
