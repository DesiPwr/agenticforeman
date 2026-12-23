package scheduler

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
)

// fakeRerouter records the tickets a run sent to another repo.
type fakeRerouter struct {
	mu    sync.Mutex
	asked []string // "DEV-1 -> o/web"
}

func (f *fakeRerouter) Reroute(_ context.Context, key, repo string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, key+" -> "+repo)
	return "planned in a run on " + repo, nil
}

func (f *fakeRerouter) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

// rerouteRig is a run of o/r whose DEV-1's builder reports blocked, DEV-1
// naming repo, with a rerouter and an architect deciding as told.
func rerouteRig(t *testing.T, repo string, decisions ...string) (*rig, *Scheduler, *fakeArchitect, *fakeRerouter) {
	t.Helper()
	r, a := stallRig(t, decisions...)
	r.tracker.mu.Lock()
	r.tracker.ready[0].Description = "Repo: " + repo + "\n\n" + r.tracker.ready[0].Description
	r.tracker.mu.Unlock()
	s := r.brokered(t, 1, a)
	s.cfg.Repos = []string{"o/r"}
	rr := &fakeRerouter{}
	s.d.Rerouter = rr
	s.d.Decisions = r.store
	return r, s, a, rr
}

// checkRerouted checks DEV-1 left the run for repo, back in the tracker's
// ready state, with no person asked.
func checkRerouted(t *testing.T, r *rig, rr *fakeRerouter, repo string) {
	t.Helper()
	tk := r.ticket(t, "DEV-1")
	if tk.State != StateDropped || !strings.Contains(tk.Waits, repo) {
		t.Errorf("DEV-1 = %+v, want out of the run, saying it belongs in %s", tk, repo)
	}
	if got := r.tracker.stateOf("DEV-1"); got != "Todo" {
		t.Errorf("DEV-1 in the tracker = %q, want back in Todo", got)
	}
	if got := rr.seen(); len(got) != 1 || got[0] != "DEV-1 -> "+repo {
		t.Errorf("rerouted %v, want DEV-1 to %s once", got, repo)
	}
	ds, err := r.store.RepoOpenPersonDecisions(context.Background(), r.runID)
	if err != nil || len(ds) != 0 {
		t.Errorf("open decisions = %+v, %v; want none: no person is asked", ds, err)
	}
	if cs := r.said(t, "DEV-1"); len(cs) == 0 || !strings.Contains(r.saidAll(t, "DEV-1"), "planned in a run on "+repo) {
		t.Errorf("timeline = %q, want it saying where it went", cs)
	}
	wantNoNotes(t, r, "DEV-1")
}

// A ticket that stalls in a run that does not hold the repo its
// Repo: line names, as a web ticket in an API run does, is taken out of the run
// and sent to that repo by afm, with neither the architect nor a person
// asked.
func TestAStalledTicketOfAnotherRepoIsRerouted(t *testing.T) {
	t.Parallel()
	r, s, a, rr := rerouteRig(t, "o/web", plan.StallHold)
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(a.stallsSeen()); n != 0 {
		t.Errorf("the architect was asked %d times, want none", n)
	}
	checkRerouted(t, r, rr, "o/web")
	if got := StallStateOf(t, r); got != StallRerouted {
		t.Errorf("stall state = %q, want rerouted", got)
	}
}

// The architect, asked about a stall, may find the ticket
// belongs to another repo; afm then sends it there, asking no person.
func TestTheArchitectSendsAStalledTicketToItsRepo(t *testing.T) {
	t.Parallel()
	r, s, a, rr := rerouteRig(t, "o/r", plan.StallElsewhere)
	a.elsewhere = "o/web"
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	checkRerouted(t, r, rr, "o/web")
}

// A run without a rerouter, as afm run's own, still takes the ticket out
// and back to ready, so a plan elsewhere picks it up.
func TestAStalledTicketOfAnotherRepoLeavesARunWithNoRerouter(t *testing.T) {
	t.Parallel()
	r, s, _, _ := rerouteRig(t, "o/web")
	s.d.Rerouter = nil
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDropped {
		t.Errorf("DEV-1 = %+v, want out of the run", tk)
	}
	if got := r.tracker.stateOf("DEV-1"); got != "Todo" {
		t.Errorf("DEV-1 in the tracker = %q, want Todo", got)
	}
}

// StallStateOf is where DEV-1's last stall stands.
func StallStateOf(t *testing.T, r *rig) string {
	t.Helper()
	state, _ := r.stallState(t)
	return state
}
