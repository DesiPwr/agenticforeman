package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// stoppedHolding records key as building, holding a lease on surface, when
// a stop released it: the server's own stop, or a crash afm found later.
func stoppedHolding(t *testing.T, r *rig, key, surface string, crashed bool) {
	t.Helper()
	ctx := context.Background()
	r.grant(t, surface, key)
	if crashed {
		if _, err := r.store.InterruptRun(ctx, r.runID, "afm ended without saying while the ticket built"); err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err := r.store.ReleaseTicketLeases(ctx, r.runID, key, store.LeaseStoppedReason); err != nil {
		t.Fatal(err)
	}
}

// DEV-1 was building on db when afm restarted, and
// DEV-2, queued for db, comes first in the plan. DEV-1 keeps db and resumes;
// DEV-2 waits on it.
func TestRestartKeepsTheLeasesOfATicketThatWasBuilding(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		crashed bool
		state   string
	}{
		{"stopped by the server", false, StateInterrupted},
		{"server crashed", true, StateBuilding},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r, p := restartedHolding(t, tc.crashed, tc.state)
			seen := watchResume(t, r)
			if err := finish(t, runAsync(ctx, r.planned(t, 2, p))); err != nil {
				t.Fatalf("Run: %v", err)
			}
			seen.check(t, r)
			wantKeptEvent(t, r, "DEV-1", "kept db across the restart")
			for _, k := range []string{"DEV-1", "DEV-2"} {
				if got := r.ticket(t, k).State; got != StateDone {
					t.Errorf("%s = %s, want done", k, got)
				}
			}
		})
	}
}

// restartedHolding is a run continued after a stop left DEV-1 building and
// holding db, its stored state then state, and DEV-2 queued for db, which
// the plan builds first.
func restartedHolding(t *testing.T, crashed bool, state string) (*rig, plan.Plan) {
	t.Helper()
	r := newRig(t, "DEV-1", "DEV-2")
	r.sandboxes.kept = true
	r.surface(t, "db", map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelProduces})
	p := plan.Derive([]plan.Surface{{Name: "db", Paths: []string{"db/**"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"db"}, Size: plan.SizeL}, {Key: "DEV-2", Produces: []string{"db"}, Size: plan.SizeS}}, nil)
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateBuilding, Branch: "dev-1-title-dev-1", Attempts: 1}, "sess-1")
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-2", State: StateQueued, Waits: "waits for DEV-1: they share the surface db (a conflict set)"}, "")
	stoppedHolding(t, r, "DEV-1", "db", crashed)
	if !crashed {
		savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: state, Branch: "dev-1-title-dev-1", Attempts: 1}, "")
	}
	return r, p
}

// resumeSeen is what held as DEV-1's session resumed: DEV-1's leases,
// whether DEV-2 had started already, and what DEV-2 waited for.
type resumeSeen struct {
	held      []string
	overtaken bool
	waits     string
}

// watchResume records, as DEV-1 resumes, what held then, waiting while
// nothing has overtaken it for DEV-2 to be recorded waiting on it.
func watchResume(t *testing.T, r *rig) *resumeSeen {
	t.Helper()
	seen := &resumeSeen{}
	r.builder.onResume = func(key string) {
		if key != "DEV-1" {
			return
		}
		seen.held = r.granted(t, "DEV-1")
		r.builder.mu.Lock()
		seen.overtaken = len(r.builder.starts) > 0
		r.builder.mu.Unlock()
		if seen.overtaken {
			return
		}
		waitFor(t, "DEV-2 to wait on DEV-1", func() bool {
			tk, err := r.store.GetTicket(context.Background(), r.runID, "DEV-2")
			seen.waits = tk.Waits
			return err == nil && strings.Contains(tk.Waits, "DEV-1")
		})
	}
	return seen
}

// check checks DEV-1's session resumed first, holding db, with DEV-2
// waiting on it and built after.
func (seen *resumeSeen) check(t *testing.T, r *rig) {
	t.Helper()
	if len(r.builder.resumes) == 0 || r.builder.resumes[0].SessionID != "sess-1" {
		t.Fatalf("resumes = %+v, want DEV-1's session resumed", r.builder.resumes)
	}
	if len(r.builder.starts) != 1 || keyOf(r.builder.starts[0].Dir) != "DEV-2" {
		t.Fatalf("%d builders started, want only DEV-2's, after DEV-1", len(r.builder.starts))
	}
	if seen.overtaken {
		t.Error("DEV-2 started before DEV-1 resumed, want DEV-1 first")
	}
	if len(seen.held) != 1 || seen.held[0] != "db" {
		t.Errorf("DEV-1 held %v as it resumed, want db kept", seen.held)
	}
	if want := "waits for DEV-1: they share the surface db (a conflict set)"; seen.waits != want {
		t.Errorf("DEV-2 waits %q, want %q", seen.waits, want)
	}
}

// wantKeptEvent checks the event log records key keeping one lease, as body.
func wantKeptEvent(t *testing.T, r *rig, key, body string) {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, key, store.EventLeaseKept)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Body != body {
		t.Errorf("kept events = %+v, want one saying %s", evs, body)
	}
}

// A ticket that kept its leases but does not start again, here because the
// plan no longer has it, lets go of them, so it keeps nobody waiting.
func TestKeptLeasesOfATicketThatDoesNotStartAreReleased(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	r.sandboxes.kept = true
	r.surface(t, "db", map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelProduces})
	p := plan.Derive([]plan.Surface{{Name: "db", Paths: []string{"db/**"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-2", Produces: []string{"db"}}}, nil)
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateInterrupted, Branch: "dev-1-title-dev-1", Attempts: 1}, "sess-1")
	stoppedHolding(t, r, "DEV-1", "db", false)
	if err := finish(t, runAsync(ctx, r.planned(t, 2, p))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %s, want built to done once DEV-1 let go of db", got)
	}
	if got := r.granted(t, "DEV-1"); len(got) != 0 {
		t.Errorf("DEV-1 still holds %v", got)
	}
}

// A lease the ticket let go of before the stop, or one another ticket holds
// now, is not kept.
func TestRestartKeepsOnlyLeasesTheStopReleased(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	r.sandboxes.kept = true
	r.surface(t, "db", nil)
	r.surface(t, "api", nil)
	r.surface(t, "web", nil)
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateInterrupted, Branch: "dev-1-title-dev-1", Attempts: 1}, "sess-1")
	gone := r.grant(t, "api", "DEV-1")
	if err := r.store.SetLeaseState(ctx, r.runID, gone.ID, store.LeaseReleased, "done with it"); err != nil {
		t.Fatal(err)
	}
	r.grant(t, "db", "DEV-1")
	r.grant(t, "web", "DEV-1")
	if _, err := r.store.ReleaseTicketLeases(ctx, r.runID, "DEV-1", store.LeaseStoppedReason); err != nil {
		t.Fatal(err)
	}
	r.grant(t, "web", "DEV-9") // took web while afm was down

	kept, err := r.store.KeepStoppedLeases(ctx, r.runID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || kept[0].Surface != "db" || kept[0].State != store.LeaseGranted {
		t.Errorf("kept %+v, want only db granted again", kept)
	}
	again, err := r.store.KeepStoppedLeases(ctx, r.runID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Errorf("kept %+v the second time, want none: db is held already", again)
	}
}
