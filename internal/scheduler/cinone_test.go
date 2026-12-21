package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// noChecksH1 is head h1 with no check reported at all, as in a repo with no
// CI workflow.
var noChecksH1 = github.CIStatus{HeadSHA: "h1"}

// movedClock is the scheduler's clock moved on by hand, as a test sets it.
func movedClock(s *Scheduler) *atomic.Int64 {
	var by atomic.Int64
	s.cfg.Clock = func() time.Time { return time.Now().Add(time.Duration(by.Load())) }
	return &by
}

// In a repo with no CI workflow a pull request waited in
// ci_pending until a person merged it, and afm never said why. Past the
// grace period (10 minutes by default) it records ci_none and holds the
// ticket saying the repo reports no checks; while it waits, the ticket says
// how long it has waited.
func TestNoChecksPastTheGraceHoldsTheTicketSayingSo(t *testing.T) {
	t.Parallel()
	r, _, s := ciRig(t, noChecksH1)
	by := movedClock(s)
	done := runAsync(context.Background(), s)

	waitForTicket(t, r, "DEV-1", StateReview, "waiting for CI: no checks reported yet (0 min)")
	by.Store(int64(3 * time.Minute))
	waitForTicket(t, r, "DEV-1", StateReview, "waiting for CI: no checks reported yet (3 min)")
	by.Store(int64(11 * time.Minute))
	waitForTicket(t, r, "DEV-1", StateHeld, CINoChecksHold)

	if got := r.ciKinds(t); !slices.Equal(got, []string{EventCIPending, EventCINone}) {
		t.Fatalf("CI events = %q, want pending then none", got)
	}
	evs := r.ciEvents(t)
	var b ciBody
	if err := json.Unmarshal([]byte(evs[1].Body), &b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.Reason, "no checks") || b.Head != "h1" || b.Allowed {
		t.Errorf("ci_none body = %+v, want its reason on h1, not allowed", b)
	}
	if st, _ := CIState(evs); st != CINone {
		t.Errorf("CI state = %q, want %q", st, CINone)
	}
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want no fix round for a repo with no checks", got)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A pack or project that allows a repo without CI has CI treated as passed
// once the grace period ends with no check.
func TestNoChecksPastTheGracePassesWhenARepoWithoutCIIsAllowed(t *testing.T) {
	t.Parallel()
	r, _, s := ciRig(t, noChecksH1)
	s.cfg.CINoChecksGrace = 50 * time.Millisecond
	s.cfg.CINoChecksAllowed = true
	done := runAsync(context.Background(), s)

	waitFor(t, "CI passed", func() bool { st, _ := r.ciState(t); return st == CIPassed })
	if got := r.ciKinds(t); !slices.Equal(got, []string{EventCIPending, EventCINone, EventCIPassed}) {
		t.Errorf("CI events = %q, want pending, none, then passed", got)
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A check that appears within the grace period is waited on as before, and
// the ticket no longer says no checks were reported.
func TestACheckAppearingWithinTheGraceIsWaitedOn(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, noChecksH1, noChecksH1, pendingOn("h1"))
	done := runAsync(context.Background(), s)

	waitFor(t, "the check read as running", func() bool { return ci.readCount() >= 4 })
	waitForTicket(t, r, "DEV-1", StateReview, "")
	if got := r.ciKinds(t); !slices.Equal(got, []string{EventCIPending, EventCIPending}) {
		t.Errorf("CI events = %q, want pending with no checks, then pending on the check", got)
	}
	if got := CIWaiting(r.ciEvents(t), time.Now()); got != "" {
		t.Errorf("CIWaiting = %q, want nothing once a check is reported", got)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A head first read with no checks, as when its workflow sits
// queued on a busy runner, then with checks for longer than the grace, was
// held at once on a later read that counted none, the grace counted from the
// first empty read. The grace counts only an unbroken stretch with no checks.
func TestChecksBetweenEmptyReadsRestartTheGrace(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, noChecksH1, pendingOn("h1"))
	by := movedClock(s)
	done := runAsync(context.Background(), s)

	waitFor(t, "the check read as running", func() bool { return ci.readCount() >= 3 })
	by.Store(int64(11 * time.Minute))
	reads := ci.readCount()
	waitFor(t, "the check read past the grace", func() bool { return ci.readCount() >= reads+2 })
	ci.script(noChecksH1, pendingOn("h1"))
	reads = ci.readCount()
	// A held ticket's checks are read no more, so ci_none ends the wait too.
	waitFor(t, "one read with no checks, then the check again", func() bool {
		return ci.readCount() >= reads+3 || slices.Contains(r.ciKinds(t), EventCINone)
	})

	if got := r.ciKinds(t); slices.Contains(got, EventCINone) {
		t.Fatalf("CI events = %q, want no ci_none once checks were reported between empty reads", got)
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestCIWaiting(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 3, 2, 30, 0, 0, time.UTC)
	none := `{"pr":5,"head":"h1","no_checks":true}`
	cases := map[string]struct {
		evs  []store.Event
		want string
	}{
		"no events":         {},
		"waiting 7 minutes": {evs: []store.Event{{Kind: EventCIPending, Body: none, CreatedAt: at}}, want: "waiting for CI: no checks reported yet (7 min)"},
		"a check running":   {evs: []store.Event{{Kind: EventCIPending, Body: `{"pr":5,"head":"h1","checks":["test"]}`, CreatedAt: at}}},
		"then passed": {evs: []store.Event{{Kind: EventCIPending, Body: none, CreatedAt: at},
			{Kind: EventCIPassed, Body: `{"pr":5}`, CreatedAt: at.Add(time.Minute)}}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := CIWaiting(c.evs, at.Add(7*time.Minute+30*time.Second)); got != c.want {
				t.Errorf("CIWaiting = %q, want %q", got, c.want)
			}
		})
	}
}
