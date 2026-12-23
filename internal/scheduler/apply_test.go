package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// criteriaTracker is the fake tracker that also reads a ticket and rewrites
// its description, as Linear does.
type criteriaTracker struct {
	*fakeTracker
	dmu  sync.Mutex
	desc map[string]string
}

func newCriteriaTracker(f *fakeTracker, desc map[string]string) *criteriaTracker {
	return &criteriaTracker{fakeTracker: f, desc: desc}
}

func (c *criteriaTracker) Get(_ context.Context, key string) (tracker.Ticket, error) {
	c.dmu.Lock()
	defer c.dmu.Unlock()
	d, ok := c.desc[key]
	if !ok {
		return tracker.Ticket{}, fmt.Errorf("get %s: %w", key, tracker.ErrNotFound)
	}
	return tracker.Ticket{Key: key, Title: "Title " + key, Description: d}, nil
}

func (c *criteriaTracker) SetDescription(_ context.Context, key, desc string) error {
	c.dmu.Lock()
	defer c.dmu.Unlock()
	c.desc[key] = desc
	return nil
}

func (c *criteriaTracker) description(key string) string {
	c.dmu.Lock()
	defer c.dmu.Unlock()
	return c.desc[key]
}

const (
	criteria137 = "The ticket timeline API.\n\n## Acceptance criteria\n\n* Each step has exactly at, kind, title and detail, and nothing more\n* Steps are oldest first\n"
	criteria138 = "The timeline page.\n\n## Acceptance criteria\n\n* Each step shows who did it\n"
	actorV3     = "* Each step has exactly at, kind, title, detail and actor\n* Steps are oldest first"
)

// run44 is the architect applying a decision as the person chose:
// DEV-137's criteria gain the actor field, and the timeline contract gets
// its next version.
func run44Architect() *fakeArchitect {
	return &fakeArchitect{apply: plan.Applied{
		Criteria:  []plan.Rewrite{{Ticket: "DEV-137", Criteria: actorV3}},
		Contracts: []plan.NextVersion{{Surface: "timeline", Change: "add actor, who did each step"}},
		Reason:    "the person chose actor fields as contract v3",
	}}
}

// timelineV2 makes DEV-137 the producer and DEV-138 a consumer of the
// timeline surface, with its contract frozen at v2.
func (r *rig) timelineV2(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: "timeline", Paths: []string{"internal/app/timeline.go"}}); err != nil {
		t.Fatal(err)
	}
	for key, rel := range map[string]string{"DEV-137": store.RelProduces, "DEV-138": store.RelConsumes} {
		if err := r.store.LinkTicketSurface(ctx, store.TicketSurface{RunID: r.runID, TicketKey: key, Surface: "timeline", Relation: rel}); err != nil {
			t.Fatal(err)
		}
	}
	for _, body := range []string{"at, kind, title", "at, kind, title, detail"} {
		cv, err := r.store.ProposeContract(ctx, r.runID, "timeline", hub.BuilderName("DEV-137"), body)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.store.FreezeContract(ctx, r.runID, "timeline", cv.Version); err != nil {
			t.Fatal(err)
		}
	}
}

// proposeV3OnResume makes key's builder propose timeline v3 when resumed,
// as the decision tells it to.
func (r *rig) proposeV3OnResume(t *testing.T, key string) {
	t.Helper()
	r.builder.onResume = func(k string) {
		if k != key {
			return
		}
		if _, err := r.store.ProposeContract(context.Background(), r.runID, "timeline", hub.BuilderName(k), "at, kind, title, detail, actor"); err != nil {
			t.Error(err)
		}
	}
}

func (r *rig) applySteps(t *testing.T, key string) map[string]appliedBody {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, key, EventDecisionApplied)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]appliedBody{}
	for _, e := range evs {
		var b appliedBody
		if err := json.Unmarshal([]byte(e.Body), &b); err != nil {
			t.Fatal(err)
		}
		out[b.Step] = b
	}
	return out
}

func answer(t *testing.T, r *rig, id int64) {
	t.Helper()
	if _, err := decision.Answer(context.Background(), r.store, id, "1", "name the person or the agent", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
}

// assertDecidedBy checks each key's timeline has decision id applied, by
// Naresh.
func assertDecidedBy(t *testing.T, r *rig, id int64, keys ...string) {
	t.Helper()
	for _, key := range keys {
		steps := r.applySteps(t, key)
		if len(steps) == 0 {
			t.Errorf("%s has no applied step, want the decision on its timeline", key)
		}
		for step, b := range steps {
			if b.By != "Naresh" || b.Decision != id {
				t.Errorf("%s's %s step = %+v, want decision %d by Naresh", key, step, b, id)
			}
		}
	}
}

func assertApplied(t *testing.T, r *rig, ct *criteriaTracker, id int64) {
	t.Helper()
	if got := ct.description("DEV-137"); !strings.Contains(got, "The ticket timeline API.") || tracker.Criteria(got) != actorV3 {
		t.Errorf("DEV-137 description = %q, want its intro kept and the criteria rewritten", got)
	}
	assertDecidedBy(t, r, id, "DEV-137", "DEV-138")
	// Only the ticket whose criteria changed is told, in one sentence.
	if cs := r.tracker.commentsOn("DEV-137"); !slices.Contains(cs, criteriaUpdated) {
		t.Errorf("comments on DEV-137 = %q, want %q", cs, criteriaUpdated)
	}
	wantNoNotes(t, r, "DEV-138")
	got, err := r.store.PersonDecisionByID(context.Background(), id)
	if err != nil || got.AppliedAt.IsZero() {
		t.Errorf("decision = %+v, %v; want it marked applied", got, err)
	}
	if steps := r.applySteps(t, "DEV-137"); steps[StepCriteria].By != "Naresh" {
		t.Errorf("DEV-137 steps = %+v, want the criteria rewrite with who decided", steps)
	}
	if steps := r.applySteps(t, "DEV-138"); steps[StepResumed].By != "Naresh" {
		t.Errorf("DEV-138 steps = %+v, want its resume with who decided", steps)
	}
}

// DEV-138 is held on the actor field with DEV-137 merged.
// The person picks the recommended option, so DEV-137's criteria are
// rewritten without reopening it, DEV-138 gets a lease to extend the
// contract itself, and its own builder session goes on with the decision,
// proposes v3 and finishes.
func TestMergedProducerLetsTheConsumerExtendTheContract(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-138")
	ct := newCriteriaTracker(r.tracker, map[string]string{"DEV-137": criteria137, "DEV-138": criteria138})
	r.timelineV2(t)
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-137", State: StateDone}); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveSession(ctx, store.Session{ID: "sess-DEV-138", RunID: r.runID, TicketKey: "DEV-138", Role: RoleBuilder, Runtime: "claude-cli"}); err != nil {
		t.Fatal(err)
	}
	r.sandboxes.kept = true
	d := fileHold(t, r)
	answer(t, r, d.ID)
	r.proposeV3OnResume(t, "DEV-138")
	a := run44Architect()
	s := r.brokered(t, 1, a)
	s.d.Tracker, s.d.Decisions = ct, r.store
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if aps := a.seenApplies(); len(aps) != 1 || aps[0].Decision.ID != d.ID || len(aps[0].Tickets) != 2 ||
		len(aps[0].Contracts) != 1 || aps[0].Contracts[0].Version != 2 {
		t.Fatalf("applies put = %+v, want decision %d with both tickets and timeline v2", aps, d.ID)
	}
	assertApplied(t, r, ct, d.ID)
	if tk := r.ticket(t, "DEV-138"); tk.State != StateDone {
		t.Errorf("DEV-138 = %q, want done", tk.State)
	}
	for _, req := range r.builder.starts {
		t.Errorf("builder started for %s, want DEV-138's session resumed and DEV-137 not reopened", keyOf(req.Dir))
	}
	assertOnePrompt(t, r.resumes(), "Naresh", "Add actor fields as contract v3", "name the person or the agent", "timeline v3", "contract_propose", "lease")
	r.assertV3By(t, "DEV-138")
	// Released as DEV-138 left building, so its reason is the release's.
	leases, _ := r.store.ListLeases(ctx, r.runID)
	if !slices.ContainsFunc(leases, func(l store.Lease) bool { return l.Surface == "timeline" && l.TicketKey == "DEV-138" }) {
		t.Errorf("leases = %+v, want DEV-138 granted timeline for the decision", leases)
	}
	if steps := r.applySteps(t, "DEV-138"); steps[StepLease].By != "Naresh" {
		t.Errorf("DEV-138 steps = %+v, want the lease with who decided", steps)
	}
}

// assertOnePrompt checks there was one resume, naming each of want.
func assertOnePrompt(t *testing.T, prompts []string, want ...string) {
	t.Helper()
	if len(prompts) != 1 {
		t.Fatalf("resumes = %q, want one", prompts)
	}
	for _, w := range want {
		if !strings.Contains(prompts[0], w) {
			t.Errorf("prompt does not name %q:\n%s", w, prompts[0])
		}
	}
}

// assertV3By checks timeline v3 is frozen, proposed by key's builder.
func (r *rig) assertV3By(t *testing.T, key string) {
	t.Helper()
	cv, err := r.store.FrozenContract(context.Background(), r.runID, "timeline")
	if err != nil || cv.Version != 3 || cv.Author != hub.BuilderName(key) {
		t.Errorf("frozen timeline = v%d by %s (%v), want v3 by %s's builder", cv.Version, cv.Author, err, key)
	}
}

// The same decision with DEV-137's pull request still open sends DEV-137
// back to building to propose v3, and DEV-138 then builds.
func TestOpenProducerGoesBackToBuilding(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-137", "DEV-138")
	r.shipper.autoMerge = false
	ct := newCriteriaTracker(r.tracker, map[string]string{"DEV-137": criteria137, "DEV-138": criteria138})
	r.timelineV2(t)
	d := fileHold(t, r)
	r.proposeV3OnResume(t, "DEV-137")
	a := run44Architect()
	s := r.brokered(t, 2, a)
	s.d.Tracker, s.d.Decisions = ct, r.store
	done := runAsync(ctx, s)
	waitFor(t, "DEV-137's pull request open", func() bool { return r.inReview("DEV-137") })

	answer(t, r, d.ID)
	waitFor(t, "DEV-137 pushed again", func() bool { return r.publishes("DEV-137") == 2 && r.inReview("DEV-137") })
	waitFor(t, "DEV-138 built", func() bool { return r.inReview("DEV-138") })
	r.personMerges(t, "DEV-137")
	r.personMerges(t, "DEV-138")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}

	assertApplied(t, r, ct, d.ID)
	assertOnePrompt(t, r.resumes(), "Naresh", "Add actor fields as contract v3", "timeline v3", "contract_propose", "Never push")
	if steps := r.applySteps(t, "DEV-137"); steps[StepSentBack].By != "Naresh" {
		t.Errorf("DEV-137 steps = %+v, want it sent back with who decided", steps)
	}
	r.assertV3By(t, "DEV-137")
	i := slices.IndexFunc(r.builder.starts, func(q runtime.Request) bool { return keyOf(q.Dir) == "DEV-138" })
	if i < 0 || !strings.Contains(r.builder.starts[i].Brief, "Add actor fields as contract v3") {
		t.Errorf("DEV-138's builder brief does not carry the decision")
	}
}

// A decision applied while a ticket is still building sends it back once
// its pull request opens: its builder may be past reading a message.
func TestABuildingTicketGoesBackOnceItsPullRequestOpens(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	r.shipper.autoMerge = false
	r.builder.hold = true
	ct := newCriteriaTracker(r.tracker, map[string]string{"DEV-1": "## Acceptance criteria\n\n* It works\n"})
	d := r.fileOnDEV1(t)
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Criteria: []plan.Rewrite{{Ticket: "DEV-1", Criteria: "* It works\n* It logs"}}, Reason: "as chosen"}})
	s.d.Tracker, s.d.Decisions = ct, r.store
	done := runAsync(ctx, s)
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("started %s, want DEV-1", got)
	}
	r.answerAndApply(t, d.ID)
	close(r.builder.release)
	waitFor(t, "DEV-1 pushed again", func() bool { return r.publishes("DEV-1") == 2 && r.inReview("DEV-1") })
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if p := r.resumes(); len(p) != 1 || !strings.Contains(p[0], "It logs") {
		t.Errorf("resumes = %q, want DEV-1 sent back once with its new criteria", p)
	}
}

// fileOnDEV1 files a decision that affects DEV-1 and holds nothing.
func (r *rig) fileOnDEV1(t *testing.T) store.PersonDecision {
	t.Helper()
	d, err := decision.File(context.Background(), r.store, store.PersonDecision{RunID: r.runID, Asker: "architect", Question: "Keep logging in DEV-1?",
		Tickets: []string{"DEV-1"}, Options: []string{"Change it", "Keep it"}, Recommended: 1, Reason: "it is noisy"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// answerAndApply answers decision id as Naresh and waits for the run to
// apply it.
func (r *rig) answerAndApply(t *testing.T, id int64) {
	t.Helper()
	ctx := context.Background()
	if _, err := decision.Answer(ctx, r.store, id, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the decision applied", func() bool {
		got, err := r.store.PersonDecisionByID(ctx, id)
		return err == nil && !got.AppliedAt.IsZero()
	})
}

// A ticket whose new criteria only drop what it was asked is not sent
// back; one whose criteria gain something is.
func TestCriteriaThatOnlyDropAreNotSentBack(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		criteria string
		sentBack bool
	}{
		{name: "drops one", criteria: "* It works"},
		{name: "adds one", criteria: "* It works\n* It logs\n* It names who", sentBack: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, ct := rewriteOpenPR(t, tt.criteria, tt.sentBack)
			if got := len(r.resumes()) > 0; got != tt.sentBack {
				t.Errorf("sent back = %v, want %v (resumes %q)", got, tt.sentBack, r.resumes())
			}
			steps := r.applySteps(t, "DEV-1")
			if _, kept := steps[StepKept]; kept == tt.sentBack {
				t.Errorf("steps = %+v, want kept %v", steps, !tt.sentBack)
			}
			if tracker.Criteria(ct.description("DEV-1")) != tt.criteria {
				t.Errorf("criteria = %q, want %q", tracker.Criteria(ct.description("DEV-1")), tt.criteria)
			}
		})
	}
}

// rewriteOpenPR runs DEV-1 to an open pull request, then applies a decision
// rewriting its criteria to criteria, and merges it once it is pushed again
// if sentBack, else a few polls later.
func rewriteOpenPR(t *testing.T, criteria string, sentBack bool) (*rig, *criteriaTracker) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.shipper.autoMerge = false
	ct := newCriteriaTracker(r.tracker, map[string]string{"DEV-1": "## Acceptance criteria\n\n* It works\n* It logs\n"})
	d := r.fileOnDEV1(t)
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Criteria: []plan.Rewrite{{Ticket: "DEV-1", Criteria: criteria}}, Reason: "as chosen"}})
	s.d.Tracker, s.d.Decisions = ct, r.store
	done := runAsync(context.Background(), s)
	waitFor(t, "DEV-1's pull request open", func() bool { return r.inReview("DEV-1") })
	r.answerAndApply(t, d.ID)
	if sentBack {
		waitFor(t, "DEV-1 pushed again", func() bool { return r.publishes("DEV-1") == 2 && r.inReview("DEV-1") })
	} else {
		passes(t, r, 5)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return r, ct
}

// The run's only ticket is held for an open decision, so
// the run waits for it rather than ending, starting no builder. Once the
// person answers, the same run applies the answer and builds the ticket
// with it.
func TestARunWaitsForAnOpenDecisionThenAppliesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-138")
	ct := newCriteriaTracker(r.tracker, map[string]string{"DEV-137": criteria137, "DEV-138": criteria138})
	r.timelineV2(t)
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-137", State: StateDone}); err != nil {
		t.Fatal(err)
	}
	d := fileHold(t, r)
	r.proposeV3OnResume(t, "DEV-138")
	s := r.brokered(t, 1, run44Architect())
	s.d.Tracker, s.d.Decisions = ct, r.store
	done := runAsync(ctx, s)

	waitForTicket(t, r, "DEV-138", StateQueued, decision.Waits(d))
	passes(t, r, 10)
	select {
	case err := <-done:
		t.Fatalf("run ended while its ticket waits for a decision: %v", err)
	default:
	}
	if n := len(r.builder.startedCh) + len(r.resumes()); n != 0 {
		t.Fatalf("%d builders started while the run waits for a decision", n)
	}

	answer(t, r, d.ID)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertApplied(t, r, ct, d.ID)
	if tk := r.ticket(t, "DEV-138"); tk.State != StateDone {
		t.Errorf("DEV-138 = %q, want done once the run applied the answer", tk.State)
	}
}

// Stopping a run that waits for a decision holds the ticket, saying which
// decision it waits for, as when a run ends.
func TestStoppingARunThatWaitsForADecisionHoldsTheTicket(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-138")
	d := fileHold(t, r)
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s)
	waitForTicket(t, r, "DEV-138", StateQueued, decision.Waits(d))
	cancel()
	if err := finish(t, done); err == nil {
		t.Fatal("Run returned nil, want the stop")
	}
	if tk := r.ticket(t, "DEV-138"); tk.State != StateHeld || tk.Waits != decision.Waits(d) {
		t.Fatalf("DEV-138 = %q waiting %q, want held waiting %q", tk.State, tk.Waits, decision.Waits(d))
	}
}
