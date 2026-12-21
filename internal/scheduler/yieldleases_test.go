package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// DEV-1's pull request 100 is open
// and a person resumed it to To Do for a fix round. DEV-2 started meanwhile
// on the surface they share and was building when afm restarted, so it kept
// that surface. Whether DEV-2 waits for DEV-1 to merge or only shares the
// surface with it, DEV-1's fix round builds first and DEV-2 waits holding no
// lease, rather than each waiting on the other until the run ends. With no
// pull request open, DEV-1 still builds before DEV-2, held for its merge.
func TestAnOpenPullRequestBuildsBeforeATicketThatKeptItsSurface(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		openPR   bool
		buildsOn []string
		waits    string
	}{
		{"held until DEV-1 merges", true, []string{"DEV-1"}, MergeWaitText([]string{"DEV-1"})},
		{"only shares the surface", true, nil, "waits for DEV-1: they share the surface screen (a conflict set)"},
		{"held until DEV-1, with no pull request, merges", false, []string{"DEV-1"}, MergeWaitText([]string{"DEV-1"})},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, p := resumedBesideKept(t, tc.openPR, tc.buildsOn)
			seen := watchFirstBuild(t, r, tc.waits)
			done := runAsync(context.Background(), r.planned(t, 2, p))
			waitForTicket(t, r, "DEV-1", StateReview, "")
			if tc.buildsOn != nil {
				waitForTicket(t, r, "DEV-2", StateQueued, tc.waits)
			}
			r.personMerges(t, "DEV-1")
			waitForTicket(t, r, "DEV-2", StateReview, "")
			r.personMerges(t, "DEV-2")
			if err := finish(t, done); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := r.builder.resumes; tc.openPR && (len(got) == 0 || got[0].SessionID != "sess-DEV-1") {
				t.Fatalf("resumes = %+v, want DEV-1's fix round first", got)
			}
			wantOnlyDEV1Held(t, seen)
			wantYielded(t, r, "DEV-2")
		})
	}
}

// The same case inside one run: DEV-1's pull request 100 is open and held,
// DEV-2 starts on the surface they share, a person resumes DEV-1 to To Do
// while DEV-2 builds, and DEV-2's builder then reports needing DEV-1's
// code, so DEV-2 is held waiting for DEV-1 to merge. DEV-1 builds its fix
// round while DEV-2 waits holding no lease.
func TestAnOpenPullRequestBuildsBeforeATicketHeldForItsMergeInOneRun(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	r.sandboxes.kept = true
	r.tracker.state["DEV-1"] = "In Progress"
	r.shipper.published["DEV-1"] = 100
	r.stallEvent(t, "DEV-1", EventStallHeld, stallBody{Reason: "CI kept failing", PR: 100, Attempt: 1, Decision: "needs a person"})
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateHeld, Branch: "afm/dev-1", PR: 100, Attempts: 1}, "sess-DEV-1")
	r.surface(t, "screen", map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelProduces})
	p := plan.Derive([]plan.Surface{{Name: "screen", Paths: []string{"screen/**"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"screen"}}, {Key: "DEV-2", Produces: []string{"screen"}}}, nil)
	r.builder.scripts["DEV-2"] = []turn{{text: needsDEV1Report}}
	// DEV-1's fix round resumes its session; DEV-2's builder starts.
	seen := watchFirstBuild(t, r, MergeWaitText([]string{"DEV-1"}))
	var started bool
	r.builder.onStart = func(key string) {
		if key != "DEV-2" || started {
			return
		}
		started = true
		resumeLive(t, r)
		waitFor(t, "DEV-1 to wait for building DEV-2", func() bool {
			tk, err := r.store.GetTicket(context.Background(), r.runID, "DEV-1")
			return err == nil && tk.Waits == "waits for DEV-2: they share the surface screen (a conflict set)"
		})
	}
	done := runAsync(context.Background(), r.planned(t, 2, p))
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	waitForTicket(t, r, "DEV-2", StateReview, "")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !started {
		t.Fatal("DEV-2 never started before DEV-1's fix round")
	}
	if got := r.builder.resumes; len(got) == 0 || got[0].SessionID != "sess-DEV-1" {
		t.Fatalf("resumes = %+v, want DEV-1's fix round first", got)
	}
	wantOnlyDEV1Held(t, seen)
	// DEV-2 let go of screen as it was held, so no wait on it formed for
	// afm to break later.
	if told := r.told(t); strings.Contains(told, "circular wait") {
		t.Errorf("inbox says %q, want no circular wait", told)
	}
}

// needsDEV1Report is a builder's report that it needs DEV-1's code.
const needsDEV1Report = "Stuck.\n\n```afm-report\n{\"status\": \"blocked\", \"summary\": \"needs the screen code DEV-1 adds\"}\n```"

// wantOnlyDEV1Held checks DEV-1 held screen, and DEV-2 nothing, as DEV-1
// built.
func wantOnlyDEV1Held(t *testing.T, seen map[string][]string) {
	t.Helper()
	if len(seen["DEV-1"]) != 1 || seen["DEV-1"][0] != "screen" || len(seen["DEV-2"]) != 0 {
		t.Errorf("as DEV-1 built, DEV-1 held %v and DEV-2 %v; want screen for DEV-1 only", seen["DEV-1"], seen["DEV-2"])
	}
}

// watchFirstBuild records the leases each ticket held as DEV-1's first
// build began, once afm recorded DEV-2 waiting with waits, as it does a
// step after starting DEV-1; DEV-1's build waits for that.
func watchFirstBuild(t *testing.T, r *rig, waits string) map[string][]string {
	t.Helper()
	seen := map[string][]string{}
	first := func(key string) {
		if key != "DEV-1" || seen["DEV-1"] != nil {
			return
		}
		waitFor(t, "DEV-2 to wait: "+waits, func() bool {
			tk, err := r.store.GetTicket(context.Background(), r.runID, "DEV-2")
			return err == nil && tk.Waits == waits
		})
		seen["DEV-1"], seen["DEV-2"] = r.granted(t, "DEV-1"), r.granted(t, "DEV-2")
	}
	r.builder.onResume, r.builder.onStart = first, first
	return seen
}

// resumedBesideKept is a run continued after a restart, where DEV-1, with
// its pull request 100 open when openPR, was resumed to To Do, else never
// built, and DEV-2, building on buildsOn, kept the surface screen they both
// produce.
func resumedBesideKept(t *testing.T, openPR bool, buildsOn []string) (*rig, plan.Plan) {
	t.Helper()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	r.sandboxes.kept = true
	r.surface(t, "screen", map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelProduces})
	p := plan.Derive([]plan.Surface{{Name: "screen", Paths: []string{"screen/**"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"screen"}}, {Key: "DEV-2", Produces: []string{"screen"}, BuildsOn: buildsOn}}, nil)
	if openPR {
		r.shipper.published["DEV-1"] = 100
		savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateResumed, Branch: "afm/dev-1", PR: 100, Attempts: 1}, "sess-DEV-1")
	}
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-2", State: StateBuilding, Branch: "afm/dev-2", Attempts: 1}, "sess-DEV-2")
	stoppedHolding(t, r, "DEV-2", "screen", false)
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-2", State: StateInterrupted, Branch: "afm/dev-2", Attempts: 1}, "")
	return r, p
}

// Two tickets of one conflict set were both building when afm restarted,
// each keeping a surface, so each waits on the other's conflict set. The
// run does not end with both held: afm breaks the cycle for the one ahead
// in build order, which builds while the other waits holding no lease, and
// the person is told why.
func TestARunNeverEndsHeldOnACycleItCanBreak(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.sandboxes.kept = true
	r.surface(t, "api", map[string]string{"DEV-1": store.RelProduces})
	r.surface(t, "db", map[string]string{"DEV-2": store.RelProduces})
	p := plan.Derive([]plan.Surface{{Name: "core", Paths: []string{"core/**"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"core"}, Size: plan.SizeS}, {Key: "DEV-2", Produces: []string{"core"}, Size: plan.SizeL}}, nil)
	for _, k := range []string{"DEV-1", "DEV-2"} {
		savedBefore(t, r, r.runID, store.Ticket{Key: k, State: StateBuilding, Attempts: 1}, "sess-"+k)
	}
	stoppedHolding(t, r, "DEV-1", "api", false)
	stoppedHolding(t, r, "DEV-2", "db", false)
	for _, k := range []string{"DEV-1", "DEV-2"} {
		savedBefore(t, r, r.runID, store.Ticket{Key: k, State: StateInterrupted, Attempts: 1}, "")
	}
	var looked bool
	var other []string
	r.builder.onResume = func(key string) {
		if key == "DEV-1" && !looked {
			looked, other = true, r.granted(t, "DEV-2")
		}
	}
	if err := finish(t, runAsync(context.Background(), r.planned(t, 2, p))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, k := range []string{"DEV-1", "DEV-2"} {
		if got := r.ticket(t, k).State; got != StateDone {
			t.Errorf("%s = %s, want done", k, got)
		}
	}
	if got := r.builder.resumes; len(got) != 2 || got[0].SessionID != "sess-DEV-1" {
		t.Fatalf("resumes = %+v, want DEV-1's session first", got)
	}
	if len(other) != 0 {
		t.Errorf("as DEV-1 built, DEV-2 held %v, want none", other)
	}
	if told := r.told(t); !strings.Contains(told, "circular wait") || !strings.Contains(told, "DEV-1 gets the lease") {
		t.Errorf("inbox says %q, want the circular wait and who goes on", told)
	}
	wantYielded(t, r, "DEV-2")
}

// In a cycle afm can break, the ticket nearest to merging goes on: one with
// a pull request open passes one ahead of it in build order.
func TestCycleIsBrokenForTheTicketNearestToMerging(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.planned(t, 2, plan.Derive(nil, []plan.Ticket{{Key: "DEV-1", Size: plan.SizeS}, {Key: "DEV-2", Size: plan.SizeL}}, nil))
	cycle := []waitEdge{{from: "DEV-1", to: "DEV-2", kind: waitSet, surface: "core"}, {from: "DEV-2", to: "DEV-1", kind: waitSet, surface: "core"}}
	tests := []struct {
		name string
		pr   map[string]int
		want string
	}{
		{"none open: ahead in build order", nil, "DEV-1"},
		{"DEV-2's fix round to its open pull request", map[string]int{"DEV-2": 100}, "DEV-2"},
		{"both open: ahead in build order", map[string]int{"DEV-1": 100, "DEV-2": 200}, "DEV-1"},
	}
	for _, tc := range tests {
		l := newLoop()
		for k, pr := range tc.pr {
			l.continuing[k] = &carried{pr: pr}
		}
		if e, ok := s.winner(l, cycle); !ok || e.from != tc.want {
			t.Errorf("%s: winner = %+v, want %s's wait ended", tc.name, e, tc.want)
		}
	}
}

// wantYielded checks the event log says key gave up the surface it kept.
func wantYielded(t *testing.T, r *rig, key string) {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, key, EventLeasesYielded)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) == 0 || evs[0].Body == "" {
		t.Errorf("%s yielded events = %+v, want one saying why", key, evs)
	}
}
