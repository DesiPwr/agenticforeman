package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// The production architect judges ticket requests.
var _ requestJudge = (*plan.Architect)(nil)

// judgingArchitect is the fake architect that judges every ticket request
// as j, keeping what it was asked.
type judgingArchitect struct {
	*fakeArchitect
	jmu    sync.Mutex
	j      decision.Judgement
	judged []plan.RequestToJudge
}

func (a *judgingArchitect) JudgeRequest(_ context.Context, rq plan.RequestToJudge) (decision.Judgement, error) {
	a.jmu.Lock()
	defer a.jmu.Unlock()
	a.judged = append(a.judged, rq)
	return a.j, nil
}

func (a *judgingArchitect) asked() []plan.RequestToJudge {
	a.jmu.Lock()
	defer a.jmu.Unlock()
	return slices.Clone(a.judged)
}

// epicTracker is the criteria tracker that names each ticket's parent.
type epicTracker struct {
	*criteriaTracker
	parents map[string]string
}

func (e *epicTracker) Get(ctx context.Context, key string) (tracker.Ticket, error) {
	t, err := e.criteriaTracker.Get(ctx, key)
	t.Parent = e.parents[key]
	return t, err
}

// judgedChargebackRig is chargebackRig with an architect judging the request as j, both
// tickets in the epics parents names.
func judgedChargebackRig(t *testing.T, j decision.Judgement, parents map[string]string) (*rig, *criteriaTracker, *Scheduler, chan int64, *judgingArchitect) {
	t.Helper()
	r, ct, s, filed := chargebackRig(t)
	arch := &judgingArchitect{fakeArchitect: &fakeArchitect{st: r.store, run: r.runID}, j: j}
	s.d.Architect = arch
	s.d.Tracker = &epicTracker{criteriaTracker: ct, parents: parents}
	return r, ct, s, filed, arch
}

// judgedEvents are the run's judgements of ticket requests.
func judgedEvents(t *testing.T, r *rig) []JudgedBody {
	t.Helper()
	evs, err := r.store.ListKindEvents(context.Background(), r.runID, EventRequestJudged)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]JudgedBody, 0, len(evs))
	for _, e := range evs {
		var b JudgedBody
		if err := json.Unmarshal([]byte(e.Body), &b); err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}

// waitJudged polls the run's judged events until they are as ok wants,
// failing with want if they never are within waitLimit. A test that waited
// on the decision reads the events with it, not once.
func waitJudged(t *testing.T, r *rig, want string, ok func([]JudgedBody) bool) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for {
		got := judgedEvents(t, r)
		if ok(got) {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("judged events = %+v, want %s", got, want)
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A criterion moved between two tickets of one epic, changing no
// requirement clause, is applied by afm without a person: the architect
// judged it, afm answered it, recorded why on the ticket and in the run's
// events, and the ticket built on its new criteria.
func TestAMoveInOneEpicIsAppliedWithoutAPerson(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	j := decision.Judgement{Kind: decision.JudgedMove, Recommended: decision.RequestApply, Reason: "search shows statements, so it belongs there"}
	r, ct, s, filed, arch := judgedChargebackRig(t, j, map[string]string{"XY-4073": "XY-4000", "XY-4080": "XY-4000"})
	done := runAsync(ctx, s)
	id := <-filed
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertMoved(t, r, ct)
	d, err := r.store.PersonDecisionByID(ctx, id)
	if err != nil || d.AnsweredBy != ArchitectBy || d.Answer != decision.RequestApply || d.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, %v; want it applied by the architect, not a person", d, err)
	}
	if asked := arch.asked(); len(asked) != 1 || asked[0].Request.Decision != id || len(asked[0].Tickets) != 2 ||
		!strings.Contains(asked[0].Tickets[1].Description, "Search finds statements") {
		t.Errorf("judged = %+v, want the request with both tickets as the tracker has them", asked)
	}
	waitJudged(t, r, "one applied, saying why", func(got []JudgedBody) bool {
		return len(got) == 1 && got[0].Applied && got[0].Ticket == "XY-4073" && strings.Contains(got[0].Reason, "same epic") &&
			strings.Contains(got[0].Reason, "belongs there")
	})
	cs := r.tracker.commentsOn("XY-4073")
	if !slices.ContainsFunc(cs, func(c string) bool {
		return strings.Contains(c, "without asking a person") && strings.Contains(c, "belongs there")
	}) {
		t.Errorf("comments on XY-4073 = %q, want the reason afm applied it itself", cs)
	}
}

// A request the architect finds changes a requirement clause, or one that
// moves a criterion into another epic, stays with a person, recommending
// the architect's own choice with its reason, never a fixed default.
func TestARequestThatChangesARequirementGoesToAPersonWithTheArchitectsRecommendation(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		j       decision.Judgement
		parents map[string]string
		want    string
	}{
		{"changes a requirement", decision.Judgement{Kind: decision.JudgedMove, ChangesRequirement: true, Recommended: decision.RequestReject,
			Reason: "statements must show chargebacks under prd 4.2"}, map[string]string{"XY-4073": "E", "XY-4080": "E"}, "requirement clause"},
		{"moves into another epic", decision.Judgement{Kind: decision.JudgedMove, Recommended: decision.RequestAsk,
			Reason: "search belongs to the search epic's owner"}, map[string]string{"XY-4073": "E", "XY-4080": "F"}, "another epic"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r, _, s, filed, _ := judgedChargebackRig(t, tt.j, tt.parents)
			done := runAsync(ctx, s)
			id := <-filed
			assertPutToAPerson(t, r, waitRecommended(t, r, id, tt.j.Recommended), tt.j, tt.want)
			if _, err := decision.Answer(ctx, r.store, id, "2", "", "Naresh", decision.ViaAfm); err != nil {
				t.Fatal(err)
			}
			if err := finish(t, done); err != nil {
				t.Fatalf("Run: %v", err)
			}
		})
	}
}

// assertPutToAPerson checks d stays open for a person, recommending j's
// choice with its reason and saying why (want), with one judged event.
func assertPutToAPerson(t *testing.T, r *rig, d store.PersonDecision, j decision.Judgement, want string) {
	t.Helper()
	for _, w := range []string{"the architect recommends option", j.Reason, want} {
		if !strings.Contains(d.Reason, w) {
			t.Errorf("reason = %q, want it to say %q", d.Reason, w)
		}
	}
	if d.State != store.PersonDecisionOpen {
		t.Errorf("decision = %+v, want it open for a person", d)
	}
	waitJudged(t, r, "one put to a person", func(got []JudgedBody) bool {
		return len(got) == 1 && !got[0].Applied && got[0].Recommended == j.Recommended
	})
}

// A builder's request for a cleanup ticket that changes no requirement
// clause is filed by afm with no person deciding it.
func TestACleanupTicketRequestIsFiledWithoutAPerson(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t)
	r.tracker.add(tracker.Ticket{ID: "id-XY-4073", Key: "XY-4073", Title: "Chargebacks", Description: desc4073})
	at := &actionTracker{criteriaTracker: newCriteriaTracker(r.tracker, map[string]string{"XY-4073": desc4073})}
	s := r.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions = at, r.store
	s.d.Architect = &judgingArchitect{fakeArchitect: &fakeArchitect{st: r.store, run: r.runID},
		j: decision.Judgement{Kind: decision.JudgedCleanup, Recommended: decision.RequestApply, Reason: "it only renames a helper"}}
	d, err := decision.FileRequest(ctx, r.store, r.runID, decision.Request{Ticket: "XY-4073", Summary: "Rename the chargeback helper",
		Criteria: []string{"The helper is named chargebackLines"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := at.filed(); len(got) != 1 || got[0].Title != "Rename the chargeback helper" {
		t.Errorf("filed = %+v, want the cleanup ticket", got)
	}
	got, err := r.store.PersonDecisionByID(ctx, d.ID)
	if err != nil || got.AnsweredBy != ArchitectBy || got.AppliedAt.IsZero() {
		t.Errorf("decision = %+v, %v; want it applied by the architect", got, err)
	}
	waitJudged(t, r, "it applied as a cleanup", func(got []JudgedBody) bool {
		return len(got) == 1 && got[0].Applied && strings.Contains(got[0].Reason, "cleanup")
	})
}

// waitRecommended waits for decision id to recommend option want.
func waitRecommended(t *testing.T, r *rig, id int64, want int) store.PersonDecision {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for {
		d, err := r.store.PersonDecisionByID(context.Background(), id)
		if err == nil && d.Recommended == want && strings.Contains(d.Reason, "architect") {
			return d
		}
		if time.Now().After(deadline) {
			t.Fatalf("decision %d = %+v, %v; want option %d recommended by the architect", id, d, err, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
