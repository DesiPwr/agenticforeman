package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
)

// A plan with A then B, B building on A's code or blocked by A in the
// tracker: B starts only once A's pull request merges, so its branch starts
// from a base that has A's code.
func TestTicketThatBuildsOnAnotherStartsOnlyAfterItMerges(t *testing.T) {
	t.Parallel()
	for name, b := range map[string]plan.Ticket{
		"builds on":  {Key: "DEV-2", BuildsOn: []string{"DEV-1"}},
		"blocked by": {Key: "DEV-2", DependsOn: []string{"DEV-1"}},
	} {
		t.Run(name, func(t *testing.T) { checkStartsAfterMerge(t, b) })
	}
}

func checkStartsAfterMerge(t *testing.T, b plan.Ticket) {
	t.Helper()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, b}, nil)
	done := runAsync(context.Background(), r.planned(t, 2, p))
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want DEV-1", got)
	}
	waitFor(t, "DEV-1's pull request", func() bool { _, ok := r.shipper.prOf("DEV-1"); return ok })
	waitForTicket(t, r, "DEV-2", StateQueued, "waiting for DEV-1 to merge")
	passes(t, r, 10)
	select {
	case key := <-r.builder.startedCh:
		t.Fatalf("%s started before DEV-1 merged", key)
	default:
	}
	r.shipper.merge("DEV-1")
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s, want DEV-2", got)
	}
	waitFor(t, "DEV-2's pull request", func() bool { _, ok := r.shipper.prOf("DEV-2"); return ok })
	r.shipper.merge("DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	events := r.sandboxes.calls()
	if i, j := slices.Index(events, "merged DEV-1"), slices.Index(events, "ready DEV-2"); i < 0 || j < i {
		t.Errorf("sandbox events %v, want DEV-1 merged before DEV-2 was built", events)
	}
}

const needsReport = "I cannot go on.\n\n```afm-report\n{\"status\": \"blocked\", \"summary\": \"needs DEV-1's code: the intake store is not on main\"}\n```"

// A builder that reports it needs the code of a planned ticket not yet
// merged puts its ticket back to wait for that merge, rather than holding it.
func TestReportedNeedOfAnUnmergedPlanTicketWaitsRatherThanHolds(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	r.builder.scripts["DEV-2"] = []turn{{text: needsReport}}
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-2"}}, nil)
	done := runAsync(context.Background(), r.planned(t, 2, p))

	waitFor(t, "DEV-1's pull request", func() bool { _, ok := r.shipper.prOf("DEV-1"); return ok })
	waitForTicket(t, r, "DEV-2", StateQueued, "waiting for DEV-1 to merge")
	if got := r.tracker.stateOf("DEV-2"); got != "Todo" {
		t.Errorf("DEV-2 is %q in the tracker, want back in Todo", got)
	}
	if cs := r.tracker.commentsOn("DEV-2"); len(cs) == 0 || !strings.Contains(cs[len(cs)-1], "waits for DEV-1 to merge") {
		t.Errorf("comments on DEV-2 = %q, want one saying it waits for DEV-1 to merge", cs)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-2", StallEventKinds...)
	if err != nil || len(evs) != 0 {
		t.Errorf("stall events on DEV-2 = %+v, %v; want none", evs, err)
	}

	r.shipper.merge("DEV-1")
	waitFor(t, "DEV-2's pull request", func() bool { _, ok := r.shipper.prOf("DEV-2"); return ok })
	r.shipper.merge("DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %q, want done", got)
	}
	n := 0
	for _, req := range r.builder.starts {
		if keyOf(req.Dir) == "DEV-2" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("DEV-2 started %d times, want twice: before and after DEV-1 merged", n)
	}
}

// A blocked report naming no unmerged planned ticket stalls as before.
func TestReportedNeedOfAMergedOrUnplannedTicketStalls(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-2")
	r.builder.scripts["DEV-2"] = []turn{{text: strings.Replace(needsReport, "DEV-1", "DEV-9", 1)}}
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-2"}}, nil)
	if err := finish(t, runAsync(context.Background(), r.planned(t, 1, p))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateStalled {
		t.Errorf("DEV-2 = %q, want stalled", got)
	}
}
