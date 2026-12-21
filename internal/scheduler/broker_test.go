package scheduler

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fakeArchitect decides as the architect's hub tools would, writing to the
// real store: it freezes or refuses each proposal, and grants or refuses
// each claim, as told.
type fakeArchitect struct {
	mu        sync.Mutex
	st        *store.Store
	run       int64
	refuse    string // non-empty: refuse with this reason
	err       error
	proposals []plan.Proposal
	claims    []plan.Claim
	changes   []plan.ChangeRequest
	// stallDecisions are the decisions on stalls, in turn; none left holds.
	stallDecisions []string
	// elsewhere is the repo a stall decided elsewhere names.
	elsewhere string
	stalls    []plan.Stall
	apply     plan.Applied // how every answered decision is applied
	applies   []plan.Apply
	// question is how each builder question is settled: answered, passed
	// or, by default, raised.
	question  string
	questions []plan.BuilderQuestion
}

func (f *fakeArchitect) DecideContract(ctx context.Context, p plan.Proposal) (plan.Ruling, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.proposals = append(f.proposals, p)
	if f.err != nil {
		return plan.Ruling{}, f.err
	}
	cv := p.Contract
	if f.refuse != "" {
		return plan.Ruling{Decision: plan.RulingRefused, Reason: f.refuse}, f.st.RefuseContract(ctx, f.run, cv.Surface, cv.Version, f.refuse)
	}
	return plan.Ruling{Decision: plan.RulingFrozen}, f.st.FreezeContract(ctx, f.run, cv.Surface, cv.Version)
}

func (f *fakeArchitect) DecideClaim(ctx context.Context, c plan.Claim) (plan.Ruling, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claims = append(f.claims, c)
	if f.err != nil {
		return plan.Ruling{}, f.err
	}
	if f.refuse != "" {
		return plan.Ruling{Decision: plan.RulingRefused, Reason: f.refuse}, f.st.SetLeaseState(ctx, f.run, c.Lease.ID, store.LeaseRefused, f.refuse)
	}
	return plan.Ruling{Decision: plan.RulingGranted}, f.st.SetLeaseState(ctx, f.run, c.Lease.ID, store.LeaseGranted, "free")
}

func (f *fakeArchitect) DecideStall(_ context.Context, st plan.Stall) (plan.Ruling, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stalls = append(f.stalls, st)
	if f.err != nil {
		return plan.Ruling{}, f.err
	}
	if len(f.stallDecisions) == 0 {
		return plan.Ruling{Decision: plan.StallHold, Reason: "nothing scripted"}, nil
	}
	d := f.stallDecisions[0]
	f.stallDecisions = f.stallDecisions[1:]
	return plan.Ruling{Decision: d, Reason: "the architect says " + d, Repo: f.elsewhere}, nil
}

func (f *fakeArchitect) stallsSeen() []plan.Stall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]plan.Stall(nil), f.stalls...)
}

// DecideChange refuses every change request, with f.refuse or a default.
func (f *fakeArchitect) DecideChange(ctx context.Context, c plan.ChangeRequest) (plan.Ruling, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changes = append(f.changes, c)
	if f.err != nil {
		return plan.Ruling{}, f.err
	}
	why := cmp.Or(f.refuse, "use what v1 has")
	return plan.Ruling{Decision: plan.RulingRefused, Reason: why},
		f.st.DecideContractChange(ctx, f.run, c.Change.ID, store.ChangeRefused, why, 0)
}

// DecideApply says to apply each answered decision as f.apply says.
func (f *fakeArchitect) DecideApply(_ context.Context, ap plan.Apply) (plan.Applied, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applies = append(f.applies, ap)
	return f.apply, f.err
}

func (f *fakeArchitect) seenApplies() []plan.Apply {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]plan.Apply(nil), f.applies...)
}

func (f *fakeArchitect) seenChanges() []plan.ChangeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]plan.ChangeRequest(nil), f.changes...)
}

func (f *fakeArchitect) seen() ([]plan.Proposal, []plan.Claim) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]plan.Proposal(nil), f.proposals...), append([]plan.Claim(nil), f.claims...)
}

func (r *rig) brokered(t *testing.T, builders int, a *fakeArchitect) *Scheduler {
	t.Helper()
	a.st, a.run = r.store, r.runID
	s := r.scheduler(t, builders)
	s.d.Architect = a
	return s
}

// proposeOnStart makes the producer DEV-1's builder propose the api contract
// as its first act, as its brief asks.
func (r *rig) proposeOnStart(t *testing.T) {
	t.Helper()
	r.builder.onStart = func(key string) {
		if key != "DEV-1" {
			return
		}
		if _, err := r.store.ProposeContract(context.Background(), r.runID, "api", hub.BuilderName(key), "GET /api returns JSON"); err != nil {
			t.Error(err)
		}
	}
}

func briefOf(t *testing.T, r *rig, key string) string {
	t.Helper()
	for _, req := range r.builder.starts {
		if keyOf(req.Dir) == key {
			return req.Brief
		}
	}
	t.Fatalf("%s never started", key)
	return ""
}

func TestProposedContractIsFrozenAndTheConsumerBuildsAgainstIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	r.proposeOnStart(t)
	a := &fakeArchitect{}
	if err := finish(t, runAsync(ctx, r.brokered(t, 2, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// The surface has no contract file, so none is suggested: afm keeps it.
	if b := briefOf(t, r, "DEV-1"); !strings.Contains(b, "contract_propose") || !strings.Contains(b, "- api (api/): no contract file") {
		t.Errorf("producer's brief does not ask for the contract first:\n%s", b)
	}
	if b := briefOf(t, r, "DEV-2"); strings.Contains(b, "contract_propose") {
		t.Errorf("consumer's brief asks it to propose a contract:\n%s", b)
	}
	proposals, _ := a.seen()
	if len(proposals) != 1 || proposals[0].Contract.Version != 1 || len(proposals[0].Consumers) != 1 ||
		proposals[0].Consumers[0].Key != "DEV-2" || proposals[0].Consumers[0].Title != "Title DEV-2" {
		t.Fatalf("proposals = %+v, want v1 put to the architect with consumer DEV-2", proposals)
	}
	if keyOf(r.builder.starts[1].Dir) != "DEV-2" {
		t.Errorf("second build = %s, want the consumer", keyOf(r.builder.starts[1].Dir))
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %q, want built once the contract froze", got)
	}
}

func TestConsumerOfARefusedContractWhoseProducerClosedUnmergedIsHeldForAPerson(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge, r.shipper.autoClose = false, true
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	r.proposeOnStart(t)
	a := &fakeArchitect{refuse: "no error cases"}
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 2, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 {
		t.Errorf("%d builds, want only the producer", len(r.builder.starts))
	}
	checkHeldForAPerson(t, r, "had its pull request closed unmerged")
}

// TestConsumerBuildsAgainstTheBaseOnceItsProducerMerged: DEV-108 produced
// store.api without proposing a contract, and DEV-107, its
// consumer, was held for a person. Once DEV-108's pull request merged, the
// base branch shows what it changed, so DEV-107 builds against that.
func TestConsumerBuildsAgainstTheBaseOnceItsProducerMerged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-107", "DEV-108")
	r.shipper.autoMerge = false
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: "store.api", Paths: []string{"internal/store/"}}); err != nil {
		t.Fatal(err)
	}
	for ticket, rel := range map[string]string{"DEV-108": store.RelProduces, "DEV-107": store.RelConsumes} {
		if err := r.store.LinkTicketSurface(ctx, store.TicketSurface{RunID: r.runID, TicketKey: ticket, Surface: "store.api", Relation: rel}); err != nil {
			t.Fatal(err)
		}
	}
	a := &fakeArchitect{}
	done := runAsync(ctx, r.brokered(t, 2, a))

	waitFor(t, "DEV-107 to wait for DEV-108's merge", func() bool { return r.mergeWait(t, "DEV-107") != "" })
	if got, want := r.mergeWait(t, "DEV-107"), "waiting for DEV-108 to merge"; got != want {
		t.Errorf("DEV-107's wait = %q, want %q", got, want)
	}
	// The merge wait is recorded before the ticket's waiting reason is saved,
	// so the reason may still say the contract wait for a moment.
	waitForTicket(t, r, "DEV-107", StateQueued, "waiting for DEV-108 to merge")
	r.shipper.merge("DEV-108")
	r.mergeOnceOpen(t, "DEV-107")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := r.ticket(t, "DEV-107").State; got != StateDone {
		t.Errorf("DEV-107 = %q, want built once DEV-108 merged", got)
	}
	if b := briefOf(t, r, "DEV-107"); !strings.Contains(b, "store.api") || !strings.Contains(b, "DEV-108") ||
		!strings.Contains(b, "as it is on the base branch") {
		t.Errorf("consumer's brief does not say it builds against store.api on the base branch:\n%s", b)
	}
	if got := r.mergeWait(t, "DEV-107"); got != "" {
		t.Errorf("DEV-107's wait = %q after it started, want none", got)
	}
	if cs := r.tracker.commentsOn("DEV-107"); len(cs) != 0 {
		t.Errorf("comments on DEV-107 = %q, want none", cs)
	}
	if proposals, _ := a.seen(); len(proposals) != 0 {
		t.Errorf("the architect was asked about %+v with nothing proposed", proposals)
	}
}

func TestConsumerWhoseProducerWillNotMergeIsHeldForAPerson(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(r *rig)
		why   string
	}{
		{"pull request closed unmerged", func(r *rig) { r.shipper.autoMerge, r.shipper.autoClose = false, true },
			"had its pull request closed unmerged"},
		{"stalled", func(r *rig) { r.builder.scripts["DEV-1"] = []turn{{text: blockedReport}, {text: blockedReport}} },
			"stalled"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, "DEV-1", "DEV-2")
			r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
			c.setup(r)
			if err := finish(t, runAsync(context.Background(), r.brokered(t, 2, &fakeArchitect{}))); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(r.builder.starts) != 1 {
				t.Errorf("%d builds, want only the producer", len(r.builder.starts))
			}
			checkHeldForAPerson(t, r, c.why)
			if got := r.mergeWait(t, "DEV-2"); got != "" {
				t.Errorf("DEV-2's wait = %q once held, want none", got)
			}
		})
	}
}

func TestConsumerOfTwoProducersWaitsForBothToMerge(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	r.shipper.autoMerge = false
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-3": store.RelProduces, "DEV-2": store.RelConsumes})
	done := runAsync(context.Background(), r.brokered(t, 3, &fakeArchitect{}))
	waitFor(t, "DEV-2 to wait for both merges", func() bool { return r.mergeWait(t, "DEV-2") == "waiting for DEV-1, DEV-3 to merge" })
	r.shipper.merge("DEV-1")
	waitFor(t, "DEV-2 to wait for DEV-3 alone", func() bool { return r.mergeWait(t, "DEV-2") == "waiting for DEV-3 to merge" })
	waitForTicket(t, r, "DEV-2", StateQueued, "waiting for DEV-3 to merge")
	r.shipper.merge("DEV-3")
	r.mergeOnceOpen(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %q, want built once both merged", got)
	}
}

// mergeOnceOpen merges the ticket's pull request as soon as it opens.
func (r *rig) mergeOnceOpen(t *testing.T, key string) {
	t.Helper()
	waitFor(t, key+"'s pull request", func() bool { _, ok := r.shipper.prOf(key); return ok })
	r.shipper.merge(key)
}

// mergeWait is the merge a ticket waits for, as GET /tickets/{key} shows it.
func (r *rig) mergeWait(t *testing.T, key string) string {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, key, MergeWaitEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	return MergeWaitState(evs)
}

// checkHeldForAPerson checks the consumer DEV-2 is held, with one comment
// naming the api surface, its producer DEV-1, and why DEV-1 will not freeze
// it.
func checkHeldForAPerson(t *testing.T, r *rig, why string) {
	t.Helper()
	if got := r.ticket(t, "DEV-2").State; got != StateHeld {
		t.Errorf("DEV-2 = %q, want held", got)
	}
	cs := r.tracker.commentsOn("DEV-2")
	if len(cs) != 1 || !strings.Contains(cs[0], "DEV-1 "+why) ||
		!strings.Contains(cs[0], "no frozen contract") || !strings.Contains(cs[0], "api") {
		t.Errorf("comments on DEV-2 = %q, want one saying api has no frozen contract and DEV-1 %s", cs, why)
	}
}

func TestProducerOfAFrozenContractIsNotAskedToProposeIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	cv, err := r.store.ProposeContract(ctx, r.runID, "api", "architect", "GET /api returns JSON")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.FreezeContract(ctx, r.runID, "api", cv.Version); err != nil {
		t.Fatal(err)
	}
	a := &fakeArchitect{}
	if err := finish(t, runAsync(ctx, r.brokered(t, 2, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if b := briefOf(t, r, "DEV-1"); strings.Contains(b, "contract_propose") {
		t.Errorf("producer of a frozen contract is asked to propose it again:\n%s", b)
	}
	if proposals, _ := a.seen(); len(proposals) != 0 {
		t.Errorf("proposals = %+v, want none", proposals)
	}
	for _, k := range []string{"DEV-1", "DEV-2"} {
		if got := r.ticket(t, k).State; got != StateDone {
			t.Errorf("%s = %q, want built", k, got)
		}
	}
}

func TestConsumerWhoseProducerWillNotBuildInThisRunIsHeldForAPerson(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(t *testing.T, r *rig) *Scheduler
		why   string
	}{
		{"not ready", func(t *testing.T, r *rig) *Scheduler {
			return r.brokered(t, 2, &fakeArchitect{})
		}, "is not ready"},
		{"built in an earlier run", func(t *testing.T, r *rig) *Scheduler {
			r.tracker.add(readyTicket("DEV-1"))
			if err := r.tracker.MoveTo(context.Background(), "DEV-1", "Done"); err != nil {
				t.Fatal(err)
			}
			return r.brokered(t, 2, &fakeArchitect{})
		}, "is not ready"},
		{"held by the plan", func(t *testing.T, r *rig) *Scheduler {
			r.tracker.add(readyTicket("DEV-1"))
			p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-2"}}, nil)
			p.Hold("DEV-1", "a person was asked")
			s := r.brokered(t, 2, &fakeArchitect{})
			s.d.Plan = p
			return s
		}, "is held by the plan: a person was asked"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, "DEV-2")
			r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
			if err := finish(t, runAsync(context.Background(), c.setup(t, r))); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(r.builder.starts) != 0 {
				t.Errorf("%d builds, want none", len(r.builder.starts))
			}
			checkHeldForAPerson(t, r, c.why)
		})
	}
}

func TestConsumerWhoseProducerWaitsOnABlockerKeepsWaiting(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-2")
	r.tracker.blocked = []tracker.Blocked{{Ticket: readyTicket("DEV-1"), By: []string{"DEV-9"}}}
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 2, &fakeArchitect{}))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if cs := r.tracker.commentsOn("DEV-2"); len(cs) != 0 {
		t.Errorf("comments on DEV-2 = %q, want none: DEV-1 may still become ready", cs)
	}
}

func TestConsumerThatAlsoProducesIsNotItsOwnProducer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge, r.shipper.autoClose = false, true
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces})
	for _, rel := range []string{store.RelProduces, store.RelConsumes} {
		if err := r.store.LinkTicketSurface(ctx, store.TicketSurface{RunID: r.runID, TicketKey: "DEV-2", Surface: "api", Relation: rel}); err != nil {
			t.Fatal(err)
		}
	}
	if err := finish(t, runAsync(ctx, r.brokered(t, 2, &fakeArchitect{}))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 {
		t.Errorf("%d builds, want only DEV-1", len(r.builder.starts))
	}
	checkHeldForAPerson(t, r, "had its pull request closed unmerged")
	if cs := r.tracker.commentsOn("DEV-2"); len(cs) == 1 && strings.Contains(cs[0], "DEV-2") {
		t.Errorf("comment names DEV-2 as its own producer: %q", cs[0])
	}
}

func TestConsumerOfASurfaceNoTicketProducesBuildsAtOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-50")
	r.apiSurface(t, map[string]string{"DEV-50": store.RelConsumes})
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-50").State; got != StateDone {
		t.Errorf("DEV-50 = %q, want built against the surface as it is on the base branch", got)
	}
}

// claimOnStart makes a builder claim db as its first act, as the hub's claim
// tool would, and wait for the decision as an agent blocked by the edit guard
// would.
func (r *rig) claimOnStart(t *testing.T) chan store.Lease {
	t.Helper()
	decided := make(chan store.Lease, 1)
	r.builder.onStart = func(key string) {
		ctx := context.Background()
		l, err := r.store.RequestLease(ctx, store.Lease{RunID: r.runID, Surface: "db", TicketKey: key, Reason: "the fix needs it"})
		if err != nil {
			t.Error(err)
			return
		}
		deadline := time.Now().Add(waitLimit)
		for time.Now().Before(deadline) {
			leases, _ := r.store.ListLeases(ctx, r.runID)
			for _, x := range leases {
				if x.ID == l.ID && x.State != store.LeaseRequested {
					decided <- x
					return
				}
			}
			// Polls state, as waitFor does, so it cannot race.
			time.Sleep(5 * time.Millisecond)
		}
		t.Error("the claim was never decided")
	}
	return decided
}

func TestClaimDuringARunIsGrantedOrRefused(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, refuse, want, reason string
	}{
		{"granted", "", store.LeaseGranted, "free"},
		{"refused", "DEV-14 holds it; wait or split the work", store.LeaseRefused, "DEV-14 holds it; wait or split the work"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, "DEV-49")
			r.surface(t, "db", nil)
			decided := r.claimOnStart(t)
			a := &fakeArchitect{refuse: c.refuse}
			if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
				t.Fatalf("Run: %v", err)
			}
			l := <-decided
			if l.State != c.want || l.Reason != c.reason {
				t.Errorf("claim = %s (%s), want %s (%s)", l.State, l.Reason, c.want, c.reason)
			}
			if _, claims := a.seen(); len(claims) != 1 || claims[0].Ticket.Title != "Title DEV-49" || claims[0].Lease.Surface != "db" {
				t.Errorf("claims = %+v, want DEV-49's db claim put to the architect", claims)
			}
		})
	}
}

func TestArchitectFailuresNeitherLoopNorHang(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	r.proposeOnStart(t)
	a := &fakeArchitect{err: errors.New("store is down")}
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 2, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if proposals, _ := a.seen(); len(proposals) != 1 {
		t.Errorf("the architect was asked %d times, want once", len(proposals))
	}

	r2 := newRig(t, "DEV-1", "DEV-2")
	r2.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	r2.proposeOnStart(t)
	err := finish(t, runAsync(context.Background(), r2.brokered(t, 2, &fakeArchitect{err: runtime.ErrAuth})))
	if !errors.Is(err, runtime.ErrAuth) {
		t.Errorf("Run = %v, want the architect's auth failure to stop the run", err)
	}
}
