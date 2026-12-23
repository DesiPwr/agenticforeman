package scheduler

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// waitingText is how a builder ended its turn: no report, its
// claim still with the architect.
const waitingText = "The architect hasn't answered my claim yet. I'll check again when the wait finishes."

// gatedArchitect grants claims through the hub, but only once gate is
// closed, so a test decides when the architect answers.
type gatedArchitect struct {
	hubArchitect
	gate <-chan struct{}
}

func (g gatedArchitect) DecideClaim(ctx context.Context, c plan.Claim) (plan.Ruling, error) {
	select {
	case <-g.gate:
	case <-ctx.Done():
		return plan.Ruling{}, fmt.Errorf("gated architect: %w", ctx.Err())
	}
	return g.hubArchitect.DecideClaim(ctx, c)
}

// gated makes r's run grant claims through the hub once the returned
// function is called.
func (r *rig) gated(t *testing.T, s *Scheduler) func() {
	t.Helper()
	if err := r.store.SaveSurface(context.Background(), store.Surface{RunID: r.runID, Name: commands, Paths: []string{"internal/app/"}}); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	s.d.Architect = gatedArchitect{hubArchitect{&fakeArchitect{st: r.store, run: r.runID}}, gate}
	return func() { close(gate) }
}

// awaiting reports whether afm recorded key's builder as waiting on an
// answer.
func (r *rig) awaiting(t *testing.T, key string) bool {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, key, EventAwaitsAnswer)
	if err != nil {
		t.Fatal(err)
	}
	return len(evs) > 0
}

func (r *rig) claimID(t *testing.T, key string) int64 {
	t.Helper()
	leases, err := r.store.ListLeases(context.Background(), r.runID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(leases, func(l store.Lease) bool { return l.TicketKey == key })
	if i < 0 {
		t.Fatalf("%s made no claim", key)
	}
	return leases[i].ID
}

// A builder that ends its turn with no report while its claim is with the
// architect is resumed with the grant once it comes, and finishes.
func TestTurnEndedWaitingOnAClaimResumesWithTheGrant(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	answer := r.gated(t, s)
	r.builder.scripts["DEV-1"] = []turn{{text: waitingText}}
	r.builder.onStart = func(key string) { r.claimAs(t, key) }
	done := runAsync(context.Background(), s)
	waitFor(t, "DEV-1 to wait on its claim", func() bool { return r.awaiting(t, "DEV-1") })
	answer()
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("DEV-1 = %q, want done", got)
	}
	r.builder.mu.Lock()
	resumes := slices.Clone(r.builder.resumes)
	r.builder.mu.Unlock()
	if len(resumes) != 1 {
		t.Fatalf("resumes = %d, want one with the answer", len(resumes))
	}
	want := fmt.Sprintf("request %d", r.claimID(t, "DEV-1"))
	if p := resumes[0].Prompt; resumes[0].SessionID != "sess-DEV-1" || !strings.Contains(p, want) || !strings.Contains(p, "granted") {
		t.Errorf("resume = %+v, want its own session told %s is granted", resumes[0], want)
	}
	if cs := r.tracker.commentsOn("DEV-1"); len(cs) != 0 {
		t.Errorf("comments on DEV-1 = %q, want none: nothing was held", cs)
	}
}

// A claim the architect does not answer in its answer time holds the ticket
// with what it waits on, not as a turn with no report.
func TestTurnEndedWaitingPastTheAnswerTimeIsHeldWaitingOnTheRequest(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.questionWait = 50 * time.Millisecond
	s := r.scheduler(t, 1)
	// No architect runs, so nothing answers the claim.
	if err := r.store.SaveSurface(context.Background(), store.Surface{RunID: r.runID, Name: commands, Paths: []string{"internal/app/"}}); err != nil {
		t.Fatal(err)
	}
	r.builder.scripts["DEV-1"] = []turn{{text: waitingText}}
	r.builder.onStart = func(key string) { r.claimAs(t, key) }
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := r.ticket(t, "DEV-1").State; got != StateStalled {
		t.Errorf("DEV-1 = %q, want stalled for a person", got)
	}
	cs := r.said(t, "DEV-1")
	want := fmt.Sprintf("waiting on request %d", r.claimID(t, "DEV-1"))
	if len(cs) == 0 || !strings.Contains(cs[len(cs)-1], want) || strings.Contains(cs[len(cs)-1], "afm-report") {
		t.Errorf("comments = %q, want one naming %q and not a missing report", cs, want)
	}
	if n := len(r.builder.resumes); n != 0 {
		t.Errorf("resumes = %d, want none: there was no answer to give", n)
	}
}

// A turn that ends with no report and no open request is judged as before:
// told once to report, then held for no report.
func TestTurnEndedWithNoReportAndNoRequestIsHeldAsBefore(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	r.builder.scripts["DEV-1"] = []turn{{text: "Working on it."}, {text: "Still working."}}
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := r.ticket(t, "DEV-1").State; got != StateStalled {
		t.Errorf("DEV-1 = %q, want stalled", got)
	}
	if r.awaiting(t, "DEV-1") {
		t.Error("DEV-1 recorded as waiting on an answer, with no request open")
	}
	cs := r.said(t, "DEV-1")
	if len(cs) == 0 || !strings.Contains(cs[len(cs)-1], "no afm-report block") {
		t.Errorf("comments = %q, want one naming the missing report", cs)
	}
	if len(r.builder.resumes) != 1 || !strings.Contains(r.builder.resumes[0].Prompt, "afm-report") {
		t.Errorf("resumes = %+v, want the one asking for the report", r.builder.resumes)
	}
}

// During a base update the builder claimed a surface to resolve the
// merge and ended its turn before the architect granted it. afm waits for
// the grant, resumes the builder with it, and the update goes on.
func TestBaseUpdateWaitsForTheClaimAndResolves(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	answer := r.gated(t, s)
	b.mu.Lock()
	b.conflicts["DEV-1"] = []string{"internal/app/a.go"}
	b.left["DEV-1"] = []string{"internal/app/a.go"}
	b.mu.Unlock()
	// The build, then the merge's resume, which claims and ends waiting.
	r.builder.scripts["DEV-1"] = []turn{{text: doneReport}, {text: waitingText}}
	var resumed atomic.Int32
	r.builder.onResume = func(key string) {
		if resumed.Add(1) == 1 {
			r.claimAs(t, key)
		}
	}
	done := runAsync(context.Background(), s)
	waitFor(t, "the PR", func() bool { _, ok := r.shipper.prOf("DEV-1"); return ok })
	b.move("b2")
	waitFor(t, "DEV-1 to wait on its claim", func() bool { return r.awaiting(t, "DEV-1") })
	answer()
	waitFor(t, "the ticket back in review", func() bool {
		r.gate.mu.Lock()
		defer r.gate.mu.Unlock()
		return len(r.gate.inputs) == 2 && r.ticket(t, "DEV-1").State == StateReview
	})
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}

	r.builder.mu.Lock()
	resumes := slices.Clone(r.builder.resumes)
	r.builder.mu.Unlock()
	if len(resumes) != 2 || !strings.Contains(resumes[1].Prompt, "granted") {
		t.Fatalf("resumes = %+v, want the merge's, then one with the grant", resumes)
	}
	if cs := r.tracker.commentsOn("DEV-1"); slices.ContainsFunc(cs, func(c string) bool { return strings.Contains(c, "did not resolve") }) {
		t.Errorf("comments = %q, want no hold for unresolved conflicts", cs)
	}
}
