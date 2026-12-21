package decision

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// intakeQuestion files one review question for a new intake of epic DEV-10.
func intakeQuestion(t *testing.T, st *store.Store) store.PersonDecision {
	t.Helper()
	ctx := context.Background()
	doc, err := st.CreateIntake(ctx, store.IntakeDoc{Name: "prd-billing", Version: "1.3", Epic: "DEV-10", Format: "markdown"},
		[]store.IntakeClause{{ID: "prd-billing@v1.3#4.2.1.s1", Requirement: "4.2.1", Sentence: 1, Text: "Totals add up."}})
	if err != nil {
		t.Fatal(err)
	}
	qs, err := st.RecordIntakeReview(ctx, doc.ID, []store.PersonDecision{{
		Asker: AskerIntake, Question: "Are totals net or gross?", Tickets: []string{"DEV-10"}, Owner: "product",
		Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}, Options: []string{"Net", "Gross"}, Recommended: 1, Reason: "the review recommends it",
	}})
	if err != nil {
		t.Fatal(err)
	}
	return qs[0]
}

// An intake question has no run, so answering it writes no run's events or
// messages; the answer is kept on the question.
func TestAnswerAnIntakeQuestion(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t)
	q := intakeQuestion(t, st)
	got, err := Answer(ctx, st, q.ID, "2", "tax shown apart", "ann", ViaAfm)
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if got.State != store.PersonDecisionAnswered || got.Answer != 2 || got.AnsweredBy != "ann" || got.IntakeID != q.IntakeID {
		t.Errorf("answered = %+v", got)
	}
}

// gettingTracker also fetches tickets; getErr fails every fetch.
type gettingTracker struct {
	*fakeTracker
	getErr error
}

func (g gettingTracker) Get(_ context.Context, key string) (tracker.Ticket, error) {
	if g.getErr != nil {
		return tracker.Ticket{}, g.getErr
	}
	return tracker.Ticket{Key: key, URL: "https://jira.example/browse/" + key, Status: "Done"}, nil
}

// linkedQuestion files an intake question linked to XY-4037, a ticket
// already asking it.
func linkedQuestion(t *testing.T, st *store.Store) store.PersonDecision {
	t.Helper()
	ctx := context.Background()
	doc, err := st.CreateIntake(ctx, store.IntakeDoc{Name: "prd-orbit", Version: "1.0", Epic: "XY-4000", Format: "markdown"},
		[]store.IntakeClause{{ID: "prd-orbit@v1.0#1.s1", Requirement: "1", Sentence: 1, Text: "Totals add up."}})
	if err != nil {
		t.Fatal(err)
	}
	qs, err := st.RecordIntakeReview(ctx, doc.ID, []store.PersonDecision{{
		Asker: AskerIntake, Question: "Are totals net or gross?", Tickets: []string{"XY-4000"}, Owner: "product",
		Options: []string{"Net", "Gross"}, Recommended: 1, Reason: "the review recommends it", TrackerKey: "XY-4037",
	}})
	if err != nil {
		t.Fatal(err)
	}
	return qs[0]
}

// A linked ticket is read like one afm filed: it gets its link, an answer
// naming no option is kept for a person, and a later one that names an
// option settles it, though the ticket is already Done.
func TestReadAnswersOnALinkedTicket(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t)
	q := linkedQuestion(t, st)
	tr := gettingTracker{fakeTracker: &fakeTracker{comments: map[string][]tracker.Comment{
		"XY-4037": {{Author: "Pat", Body: "Answer: whatever finance says"}},
	}}}
	if err := ReadAnswers(ctx, st, tr, openOf(t, st)); err != nil {
		t.Fatalf("ReadAnswers: %v", err)
	}
	got, _ := st.PersonDecisionByID(ctx, q.ID)
	if got.State != store.PersonDecisionOpen || got.TrackerAnswer != "whatever finance says" || got.TrackerAnswerBy != "Pat" ||
		got.TrackerURL != "https://jira.example/browse/XY-4037" {
		t.Fatalf("decision = %+v, want it open with the answer kept and the link filled", got)
	}
	tr.comments["XY-4037"] = append(tr.comments["XY-4037"], tracker.Comment{Author: "Pat", Body: "Answer: option 2"})
	if err := ReadAnswers(ctx, st, tr, openOf(t, st)); err != nil {
		t.Fatalf("ReadAnswers: %v", err)
	}
	if got, _ = st.PersonDecisionByID(ctx, q.ID); got.State != store.PersonDecisionAnswered || got.Answer != 2 || got.AnsweredBy != "Pat" {
		t.Errorf("decision = %+v, want option 2 by Pat", got)
	}
	if len(tr.filed) != 0 || len(tr.links) != 0 {
		t.Errorf("filed %v, linked %v; a linked question is never filed again", tr.filed, tr.links)
	}
}

// A ticket the tracker cannot fetch still has its answer read.
func TestReadAnswersWhenTheLinkCannotBeFilled(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t)
	q := linkedQuestion(t, st)
	tr := gettingTracker{fakeTracker: &fakeTracker{comments: map[string][]tracker.Comment{
		"XY-4037": {{Author: "Pat", Body: "Answer: Gross"}},
	}}, getErr: errors.New("tracker is slow")}
	if err := ReadAnswers(ctx, st, tr, openOf(t, st)); err == nil || !strings.Contains(err.Error(), "XY-4037") {
		t.Errorf("ReadAnswers = %v, want the failed link named", err)
	}
	if got, _ := st.PersonDecisionByID(ctx, q.ID); got.Answer != 2 || got.TrackerURL != "" {
		t.Errorf("decision = %+v, want answered with no link", got)
	}
}

// Filed in the tracker, an intake question blocks its epic, names its
// owner, clauses and intake, and an answer given there is read back.
func TestIntakeQuestionInTheTracker(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t)
	q := intakeQuestion(t, st)
	tr := &fakeTracker{comments: map[string][]tracker.Comment{}}
	if err := FileInTracker(ctx, st, tr, tracker.Query{Team: "DEV", Project: "P"}, openOf(t, st), BecauseIntake); err != nil {
		t.Fatalf("FileInTracker: %v", err)
	}
	if len(tr.filed) != 1 {
		t.Fatalf("filed %d, want 1", len(tr.filed))
	}
	f := tr.filed[0]
	if f.Blocks != "DEV-10" || f.Summary != "Q: Are totals net or gross?" || !strings.Contains(f.Context, "product") ||
		!strings.Contains(f.Context, "prd-billing@v1.3#4.2.1.s1") || !strings.Contains(f.Source, "intake") || strings.Contains(f.Source, "run 0") {
		t.Errorf("question = %+v, want it blocking the epic with its owner, clause and intake", f)
	}
	tr.comments["DEV-201"] = []tracker.Comment{{Author: "Pat", Body: "Answer: 1"}}
	if err := ReadAnswers(ctx, st, tr, openOf(t, st)); err != nil {
		t.Fatalf("ReadAnswers: %v", err)
	}
	got, _ := st.PersonDecisionByID(ctx, q.ID)
	if got.State != store.PersonDecisionAnswered || got.Answer != 1 || got.AnsweredBy != "Pat" {
		t.Errorf("decision = %+v, want the tracker's answer recorded", got)
	}
}
