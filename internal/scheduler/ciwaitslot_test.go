package scheduler

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// While a ticket waits on CI with no fix round possible from that
// wait (its review passed, its tests still run), the next ready ticket that
// shares none of its surfaces builds on the one builder. This held before
// A ticket gives up its builder slot and leases when its pull
// request opens (collect), and CI is polled outside any build. The test
// pins it; counting waiting pull requests as busy builders makes it fail.
func TestTheNextTicketBuildsWhileOneWaitsOnCI(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.shipper.autoMerge = false
	p := plan.Derive([]plan.Surface{{Name: "api", Paths: []string{"api/**"}}, {Name: "web", Paths: []string{"web/**"}}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"api"}}, {Key: "DEV-2", Produces: []string{"web"}}}, nil)
	s := r.planned(t, 1, p)
	r.surface(t, "api", map[string]string{"DEV-1": store.RelProduces})
	r.surface(t, "web", map[string]string{"DEV-2": store.RelProduces})
	s.cfg.ReviewChecks = []string{"Claude review"}
	ci := &fakeCI{statuses: []github.CIStatus{{HeadSHA: "h1", Reported: 2, Pending: []string{"test"},
		Checks: []github.CheckResult{{Name: "Claude review", Result: github.ResultPassed}, {Name: "test", Result: github.ResultPending}}}}}
	s.d.CI = ci
	done := runAsync(context.Background(), s)
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s", got)
	}
	waitFor(t, "DEV-1 waiting on CI", func() bool { st, _ := r.ciState(t); return st == CIPending })

	r.builder.mu.Lock()
	r.builder.hold = true
	r.builder.mu.Unlock()
	r.tracker.add(readyTicket("DEV-2"))
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s", got)
	}
	if st, _ := r.ciState(t); st != CIPending || r.ticketState("DEV-1") != StateReview {
		t.Fatalf("DEV-1 = %s with CI %s, want still in review waiting on CI", r.ticketState("DEV-1"), st)
	}
	close(r.builder.release)
	waitFor(t, "DEV-2's pull request", func() bool { return r.ticketState("DEV-2") == StateReview })
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
