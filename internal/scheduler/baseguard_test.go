package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// conflictOn makes DEV-1's open pull request conflict with the base from
// now on, leaving files in conflict once the base is merged in.
func (f *fakeBases) conflictOn(files ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.conflicts["DEV-1"] = files
	f.left["DEV-1"] = files
}

// surfacesIn lists the surfaces whose leases are in state, in the run.
func (r *rig) surfacesIn(t *testing.T, state string) []string {
	t.Helper()
	leases, err := r.store.ListLeases(context.Background(), r.runID)
	if err != nil {
		t.Error(err)
	}
	var surfaces []string
	for _, l := range leases {
		if l.State == state {
			surfaces = append(surfaces, l.Surface)
		}
	}
	return surfaces
}

func TestBaseUpdateGetsThePlansLeases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, b, s := baseRig(t, "DEV-1")
	r.surface(t, "api", map[string]string{"DEV-1": store.RelProduces})
	b.conflictOn("api/a.go")
	held := make(chan []string, 1)
	b.onMerge = func(string) { held <- r.surfacesIn(t, store.LeaseGranted) }
	done := runAsync(ctx, s)
	select {
	case got := <-held:
		if !slices.Equal(got, []string{"api"}) {
			t.Errorf("leases held while merging the base = %v, want the plan's api", got)
		}
	case <-time.After(waitLimit):
		t.Fatal("the base was never merged in")
	}
	// One lease for the build, one for the update, each ended with it.
	waitFor(t, "the update's lease released once it finished", func() bool {
		return slices.Equal(r.surfacesIn(t, store.LeaseReleased), []string{"api", "api"})
	})
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A ticket of a conflict set no longer starts while the other's pull
// request is open, but one can still build then, as a retry or
// one afm let past a circular wait does. The open pull request's base
// update waits for it.
func TestBaseUpdateWaitsForItsConflictSet(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	p := plan.Derive([]plan.Surface{{Name: "s", Paths: []string{"s/**"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"s"}}, {Key: "DEV-2", Produces: []string{"s"}}}, nil)
	s := r.planned(t, 2, p)
	l := newLoop()
	l.waiting["DEV-1"] = waitingPR{pr: 7, t: readyTicket("DEV-1")}
	l.inflight["DEV-2"] = true

	if s.mayUpdate(ctx, l, "DEV-1") {
		t.Fatal("the base update of DEV-1 may start while DEV-2, in its conflict set, builds")
	}
	if why := l.awaiting["DEV-1"]; !strings.Contains(why, "conflict set") {
		t.Errorf("waits %q, want its conflict set named", why)
	}
	delete(l.inflight, "DEV-2")
	if !s.mayUpdate(ctx, l, "DEV-1") {
		t.Error("the base update still waits once DEV-2 stopped building")
	}
}

// Producers of an additive surface build at once, so a file both edit is no
// build-time lock: once one merges, the base is merged into the other and its
// checks run again, as for any base-merge conflict, even while a third
// producer of the surface is building.
func TestAdditiveSurfaceClashIsABaseMergeNotALock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: "s", Paths: []string{"s/"}, Additive: true}); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"DEV-1", "DEV-2"} {
		if err := r.store.LinkTicketSurface(ctx, store.TicketSurface{RunID: r.runID, TicketKey: k, Surface: "s", Relation: store.RelProduces}); err != nil {
			t.Fatal(err)
		}
	}
	b := newBases("b1")
	p := plan.Derive([]plan.Surface{{Name: "s", Paths: []string{"s/**"}, Additive: true}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"s"}}, {Key: "DEV-2", Produces: []string{"s"}}}, nil)
	s := r.planned(t, 2, p)
	s.d.Bases = b
	release := make(chan struct{})
	r.builder.onStart = func(key string) {
		if key == "DEV-2" {
			<-release
		}
	}
	done := runAsync(ctx, s)
	waitFor(t, "DEV-1's PR", func() bool { _, ok := r.shipper.prOf("DEV-1"); return ok })

	// Another ticket's change to s/index.go merged into the base.
	b.conflictOn("s/index.go")
	b.move("b2")
	waitFor(t, "the base merged into DEV-1 while DEV-2 builds", func() bool { return slices.Equal(b.mergedInto(), []string{"DEV-1"}) })
	waitFor(t, "the review gate again", func() bool {
		r.gate.mu.Lock()
		defer r.gate.mu.Unlock()
		return len(r.gate.inputs) == 2
	})
	close(release)
	waitFor(t, "DEV-2's PR", func() bool { _, ok := r.shipper.prOf("DEV-2"); return ok })
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestBaseIsFetchedOncePerPoll(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	r.shipper.autoMerge = false
	// No tick comes during the test: every loop is a build finishing.
	r.poll = time.Hour
	b := newBases("b1")
	s := r.scheduler(t, 1)
	s.d.Bases = b
	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s)
	waitFor(t, "every PR checked against b1", func() bool {
		return b.checked("DEV-1@b1") == 1 && b.checked("DEV-2@b1") == 1 && b.checked("DEV-3@b1") == 1
	})
	cancel()
	if err := finish(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want stopped", err)
	}
	if n := b.fetched(); n != 1 {
		t.Errorf("fetched the base %d times in one poll, want once", n)
	}
}

func TestStoppingMidUpdateInterruptsTheTicket(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b.conflictOn("a.go")
	// afm is stopped while the builder resolves the merge.
	b.onMerge = func(string) { cancel() }
	r.builder.scripts["DEV-1"] = []turn{{text: doneReport}, {err: fmt.Errorf("agent stopped: %w", context.Canceled)}}
	if err := finish(t, runAsync(ctx, s)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want stopped", err)
	}
	pr, _ := r.shipper.prOf("DEV-1")
	tk := r.ticket(t, "DEV-1")
	if tk.State != StateInterrupted || tk.PR != pr {
		t.Errorf("ticket = %s with PR %d, want interrupted with its PR %d kept", tk.State, tk.PR, pr)
	}
	comments := r.tracker.commentsOn("DEV-1")
	if len(comments) != 1 || !strings.Contains(comments[0], "stopped") || !strings.Contains(comments[0], "refs/afm/recovery/DEV-1/1") {
		t.Errorf("comments = %q, want one saying afm stopped and where the work is", comments)
	}
}

func TestBaseUpdateStallsOnAMovedBranchOrARebase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		mergeErr   error
		resolveErr error
		want       []string
	}{
		{
			name:     "someone pushed to the pull request",
			mergeErr: fmt.Errorf("sandbox DEV-1: %w: at c2 on the remote, afm's copy at c1", sandbox.ErrBranchMoved),
			want:     []string{sandbox.ErrBranchMoved.Error(), "c2", "pushed to the pull request"},
		},
		{
			name:       "the builder rebased",
			resolveErr: fmt.Errorf("sandbox DEV-1: %w", sandbox.ErrRebased),
			want:       []string{sandbox.ErrRebased.Error(), "a.go"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, b, s := baseRig(t, "DEV-1")
			b.conflictOn("a.go")
			b.mergeErr["DEV-1"] = tt.mergeErr
			b.resolveErr["DEV-1"] = tt.resolveErr
			if err := runBounded(t, s); err != nil {
				t.Fatalf("Run: %v", err)
			}
			assertStalledNaming(t, r, tt.want)
			r.shipper.mu.Lock()
			pushes := r.shipper.publishes["DEV-1"]
			r.shipper.mu.Unlock()
			if pushes != 1 {
				t.Errorf("published %d times, want only the first", pushes)
			}
			if tt.resolveErr != nil && !slices.Equal(b.tips, []string{"tip-DEV-1"}) {
				t.Errorf("checked the merge against tips %v, want the branch's tip before the merge", b.tips)
			}
		})
	}
}
