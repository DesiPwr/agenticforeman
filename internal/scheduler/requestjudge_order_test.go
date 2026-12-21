package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// errWrite is the failure judgingStore gives a write it is told to fail.
var errWrite = errors.New("store write failed")

// judgingStore is the real store with its recommend and answer writes made
// slow (pause after the write lands) or failing (no write at all), so a
// test sees what a reader finds between judgedRequest's two writes.
type judgingStore struct {
	*store.Store
	pause      time.Duration
	failRecomm bool
	failAnswer bool
}

func (j *judgingStore) RecommendPersonDecision(ctx context.Context, id int64, option int, reason string) error {
	if j.failRecomm {
		return errWrite
	}
	err := j.Store.RecommendPersonDecision(ctx, id, option, reason)
	time.Sleep(j.pause)
	return err //nolint:wrapcheck // the real store's own error
}

func (j *judgingStore) AnswerPersonDecision(ctx context.Context, id int64, option int, note, by string) (store.PersonDecision, error) {
	if j.failAnswer {
		return store.PersonDecision{}, errWrite
	}
	d, err := j.Store.AnswerPersonDecision(ctx, id, option, note, by)
	time.Sleep(j.pause)
	return d, err //nolint:wrapcheck // as above
}

// judgingPause is how long judgingStore holds a write before the next one:
// far longer than a reader polling the decision takes to see it.
const judgingPause = 500 * time.Millisecond

// A reader who sees the architect's recommendation on the decision also
// sees its judged event, however long the store takes between the two.
func TestAJudgedRequestsEventIsVisibleOnceItsRecommendationIs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	j := decision.Judgement{Kind: decision.JudgedMove, Recommended: decision.RequestAsk, Reason: "search belongs to the search epic's owner"}
	r, _, s, filed, _ := judgedChargebackRig(t, j, map[string]string{"XY-4073": "E", "XY-4080": "F"})
	s.d.Decisions = &judgingStore{Store: r.store, pause: judgingPause}
	done := runAsync(ctx, s)
	id := <-filed
	waitRecommended(t, r, id, j.Recommended)
	if got := judgedEvents(t, r); len(got) != 1 || got[0].Applied {
		t.Errorf("judged events once recommended = %+v, want the one putting it to a person", got)
	}
	if _, err := decision.Answer(ctx, r.store, id, "2", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A reader who sees the architect's answer on the decision also sees its
// judged event.
func TestAnAppliedRequestsEventIsVisibleOnceItsAnswerIs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, id := cleanupRequest(t, &judgingStore{pause: judgingPause}, decision.Judgement{Kind: decision.JudgedCleanup,
		Recommended: decision.RequestApply, Reason: "it only renames a helper"})
	done := runAsync(ctx, s)
	waitFor(t, "the architect's answer", func() bool {
		d, err := r.store.PersonDecisionByID(ctx, id)
		return err == nil && d.AnsweredBy == ArchitectBy
	})
	if got := judgedEvents(t, r); len(got) != 1 || !got[0].Applied {
		t.Errorf("judged events once answered = %+v, want the one applying it", got)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// filingStore is the real store with the write of a ticket request's filed
// event held until release closes, so a test sees what the scheduler does
// between FileRequest's two writes: the decision row is there, its request
// is not yet. held closes once the event is waiting.
type filingStore struct {
	*store.Store
	held    chan struct{}
	release chan struct{}
}

func (f *filingStore) AppendEvent(ctx context.Context, e store.Event) (store.Event, error) {
	if e.Kind == decision.EventRequestFiled {
		close(f.held)
		<-f.release
	}
	return f.Store.AppendEvent(ctx, e) //nolint:wrapcheck // the real store's own error
}

// A request the scheduler sees filed before its request can be read is
// judged once it can be, not skipped for the rest of the run.
// TestAMoveInOneEpicIsAppliedWithoutAPerson hung this way, reproduced
// under -race -count: the broker read the decision open between
// FileRequest's decision row and its ticket_request_filed event, marked it
// tried, and no judgement ever came.
func TestARequestSeenBeforeItsFiledEventIsStillJudged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	j := decision.Judgement{Kind: decision.JudgedMove, Recommended: decision.RequestApply, Reason: "search shows statements, so it belongs there"}
	r, ct, s, _, _ := judgedChargebackRig(t, j, map[string]string{"XY-4073": "XY-4000", "XY-4080": "XY-4000"})
	fs := &filingStore{Store: r.store, held: make(chan struct{}), release: make(chan struct{})}
	filed := make(chan int64, 1)
	r.gate.onRun = func(key string, run int) {
		if run != 1 {
			r.gate.mu.Lock()
			delete(r.gate.outcomes, key)
			r.gate.mu.Unlock()
			return
		}
		d, err := decision.FileRequest(ctx, fs, r.runID, decision.Request{Ticket: key,
			Summary: "Move the chargeback criterion to the Search route", Criterion: chargeback, MoveTo: []string{"XY-4080"}, ProposedBy: "qa"})
		if err != nil {
			t.Error(err)
			return
		}
		r.gate.mu.Lock()
		r.gate.outcomes[key] = review.Outcome{Waiting: []review.Requested{{Decision: d.ID, Criterion: chargeback}}}
		r.gate.mu.Unlock()
		filed <- d.ID
	}
	done := runAsync(ctx, s)
	select {
	case <-fs.held:
	case <-time.After(waitLimit):
		t.Fatal("the request was never filed")
	}
	// Each pass puts the next request to the architect: these see the
	// decision open with no request to read.
	passes(t, r, 3)
	close(fs.release)
	id := <-filed
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertMoved(t, r, ct)
	if d, err := r.store.PersonDecisionByID(ctx, id); err != nil || d.AnsweredBy != ArchitectBy || d.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, %v; want it applied by the architect", d, err)
	}
}

// cleanupRequest is a run with XY-4073 asking for a cleanup ticket, its
// decisions in js over the rig's store, and an architect judging it as j.
func cleanupRequest(t *testing.T, js *judgingStore, j decision.Judgement) (*rig, *Scheduler, int64) {
	t.Helper()
	r := newRig(t)
	r.tracker.add(tracker.Ticket{ID: "id-XY-4073", Key: "XY-4073", Title: "Chargebacks", Description: desc4073})
	js.Store = r.store
	s := r.scheduler(t, 1)
	s.d.Tracker = &actionTracker{criteriaTracker: newCriteriaTracker(r.tracker, map[string]string{"XY-4073": desc4073})}
	s.d.Decisions = js
	s.d.Architect = &judgingArchitect{fakeArchitect: &fakeArchitect{st: r.store, run: r.runID}, j: j}
	d, err := decision.FileRequest(context.Background(), r.store, r.runID, decision.Request{Ticket: "XY-4073",
		Summary: "Rename the chargeback helper", Criteria: []string{"The helper is named chargebackLines"}})
	if err != nil {
		t.Fatal(err)
	}
	return r, s, d.ID
}

// A request whose judged event is recorded but whose recommendation or
// answer then fails to write is judged once: a later loop, as after a
// restart, never judges it again.
func TestARequestWhoseJudgementFailsToWriteIsJudgedOnce(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		js   *judgingStore
		j    decision.Judgement
	}{
		{"recommend fails", &judgingStore{failRecomm: true}, decision.Judgement{Kind: decision.JudgedCleanup,
			ChangesRequirement: true, Recommended: decision.RequestReject, Reason: "it changes prd 4.2"}},
		{"answer fails", &judgingStore{failAnswer: true}, decision.Judgement{Kind: decision.JudgedCleanup,
			Recommended: decision.RequestApply, Reason: "it only renames a helper"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assertJudgedOnce(t, tt.js, tt.j)
		})
	}
}

// assertJudgedOnce judges a cleanup request as j over js, then checks one
// judged event was recorded and a fresh loop finds nothing left to judge.
func assertJudgedOnce(t *testing.T, js *judgingStore, j decision.Judgement) {
	t.Helper()
	ctx := context.Background()
	r, s, id := cleanupRequest(t, js, j)
	if _, ok, err := s.nextJudgement(ctx, newLoop()); err != nil || !ok {
		t.Fatalf("nextJudgement before judging = %v, %v; want the request to judge", ok, err)
	}
	d, err := r.store.PersonDecisionByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	rq, err := decision.RequestOf(ctx, r.store, id)
	if err != nil {
		t.Fatal(err)
	}
	s.judgedRequest(ctx, d, rq, j, nil)
	if got := judgedEvents(t, r); len(got) != 1 {
		t.Errorf("judged events = %+v, want the one judgement", got)
	}
	if _, ok, err := s.nextJudgement(ctx, newLoop()); err != nil || ok {
		t.Errorf("nextJudgement after judging = %v, %v; want nothing left to judge", ok, err)
	}
}
