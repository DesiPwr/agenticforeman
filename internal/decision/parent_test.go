package decision

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// parentTracker fetches tickets with the parents it is given; a key it
// lacks is not found, and getErr fails every fetch.
type parentTracker struct {
	*fakeTracker
	parents map[string]string
	getErr  error
}

func (p parentTracker) Get(_ context.Context, key string) (tracker.Ticket, error) {
	if p.getErr != nil {
		return tracker.Ticket{}, p.getErr
	}
	parent, ok := p.parents[key]
	if !ok {
		return tracker.Ticket{}, fmt.Errorf("get %s: %w", key, tracker.ErrNotFound)
	}
	return tracker.Ticket{Key: key, Parent: parent}, nil
}

// A question is filed under an epic, so its owner can be told: an intake's
// under the intake's epic, a run's under the parent of the ticket it blocks
// or relates to. One with no parent to find is filed all the same.
func TestAQuestionIsFiledUnderItsEpic(t *testing.T) {
	down := errors.New("tracker timed out")
	run := run44
	request := func(runID int64) store.PersonDecision {
		d := run44(runID)
		d.Asker, d.Hold = AskerTicketRequest, nil
		return d
	}
	tests := []parentCase{
		{name: "intake", parents: map[string]string{"DEV-10": "DEV-1"}, want: "DEV-10"},
		{name: "intake whose epic cannot be read now", getErr: down, want: "DEV-10"},
		{name: "intake whose epic is no ticket", wantErr: tracker.ErrNotFound},
		{name: "run, under the held ticket's parent", ask: run, parents: map[string]string{"DEV-137": "DEV-1", "DEV-138": "DEV-100"}, want: "DEV-100"},
		{name: "run, under the related ticket's parent", ask: request, parents: map[string]string{"DEV-137": "DEV-100", "DEV-138": "DEV-1"}, want: "DEV-100"},
		{name: "run, ticket with no parent", ask: run, parents: map[string]string{"DEV-137": "DEV-1", "DEV-138": ""}},
		{name: "run, ticket that cannot be read", ask: run, getErr: down, wantErr: down},
	}
	for _, tt := range tests {
		t.Run(tt.name, tt.check)
	}
}

// parentCase is a question filed in a tracker of these parents, and the
// parent it is filed under. One with no ask is an intake's.
type parentCase struct {
	name    string
	ask     func(runID int64) store.PersonDecision
	parents map[string]string
	getErr  error
	want    string
	wantErr error
}

func (tt parentCase) file(t *testing.T, st *store.Store, runID int64) store.PersonDecision {
	t.Helper()
	if tt.ask == nil {
		return intakeQuestion(t, st)
	}
	d, err := File(context.Background(), st, tt.ask(runID))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (tt parentCase) check(t *testing.T) {
	ctx := context.Background()
	st, r := openStore(t)
	d := tt.file(t, st, r.ID)
	tr := parentTracker{fakeTracker: &fakeTracker{}, parents: tt.parents, getErr: tt.getErr}
	res, err := FileQuestions(ctx, st, tr, tracker.Query{Team: "DEV"}, openOf(t, st), Filing{})
	if !errors.Is(err, tt.wantErr) {
		t.Errorf("err = %v, want %v", err, tt.wantErr)
	}
	if len(tr.filed) != 1 || tr.filed[0].Parent != tt.want {
		t.Fatalf("filed %+v, want one question under %q", tr.filed, tt.want)
	}
	if res.Tickets[d.ID].Key != "DEV-201" {
		t.Errorf("tickets = %+v, want decision %d's DEV-201", res.Tickets, d.ID)
	}
	got, _ := st.PersonDecisionByID(ctx, d.ID)
	if got.TrackerKey != "DEV-201" || (tt.wantErr != nil) != (got.TrackerError != "") {
		t.Errorf("decision = key %q, error %q; want the key kept and a parent not found noted", got.TrackerKey, got.TrackerError)
	}
}

// unsettled makes each question but cannot set its parent or assignee.
type unsettled struct {
	fakeTracker
	tries int
}

func (u *unsettled) FileQuestion(ctx context.Context, q tracker.Question) (tracker.Ticket, error) {
	u.tries++
	t, _ := u.fakeTracker.FileQuestion(ctx, q)
	t.Unassigned = true
	return t, errors.New("parent and assignee not set")
}

func TestAParentOrAssigneeNotSetIsNotFiledAgain(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t)
	d := intakeQuestion(t, st)
	tr := &unsettled{}
	res, err := FileQuestions(ctx, st, tr, tracker.Query{Team: "DEV"}, openOf(t, st), Filing{})
	if err == nil || !res.Tickets[d.ID].Unassigned {
		t.Fatalf("FileQuestions = %+v, %v; want the failure and the ticket as returned", res, err)
	}
	for range 3 {
		if _, err := FileQuestions(ctx, st, tr, tracker.Query{Team: "DEV"}, openOf(t, st), Filing{Force: true}); err != nil {
			t.Fatalf("FileQuestions again: %v", err)
		}
	}
	got, _ := st.PersonDecisionByID(ctx, d.ID)
	if tr.tries != 1 || got.TrackerKey != "DEV-201" || !strings.Contains(got.TrackerError, "not set") {
		t.Errorf("filed %d times, decision key %q, error %q; want once, with the failure noted", tr.tries, got.TrackerKey, got.TrackerError)
	}
}
