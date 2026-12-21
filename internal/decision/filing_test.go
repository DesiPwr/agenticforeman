package decision

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// shortening is a tracker that makes each question but cuts its title, so
// it reads back otherwise, as one real pack did.
type shortening struct {
	fakeTracker
	tries int
}

func (s *shortening) FileQuestion(_ context.Context, q tracker.Question) (tracker.Ticket, error) {
	s.tries++
	s.filed = append(s.filed, q)
	key := fmt.Sprintf("XY-%d", 4537+s.tries)
	return tracker.Ticket{Key: key, URL: "https://jira/" + key},
		fmt.Errorf("file question %s: reads back with another title: %w", key, tracker.ErrReadBack)
}

func TestAMismatchedReadBackKeepsTheKeyAndIsNotFiledAgain(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, _ := File(ctx, st, run44(run.ID))
	tr := &shortening{}
	q := tracker.Query{Team: "XY"}
	if _, err := FileQuestions(ctx, st, tr, q, openOf(t, st), Filing{}); !errors.Is(err, tracker.ErrReadBack) {
		t.Fatalf("FileQuestions err = %v, want the read-back mismatch reported", err)
	}
	for range 3 {
		if _, err := FileQuestions(ctx, st, tr, q, openOf(t, st), Filing{}); err != nil {
			t.Fatalf("FileQuestions again: %v", err)
		}
	}
	if tr.tries != 1 {
		t.Fatalf("filed %d questions, want 1: a ticket that reads back otherwise still exists", tr.tries)
	}
	got, _ := st.PersonDecisionByID(ctx, d.ID)
	if got.TrackerKey != "XY-4538" || !strings.Contains(got.TrackerError, "another title") {
		t.Fatalf("decision = key %q, error %q; want XY-4538 kept with the mismatch noted", got.TrackerKey, got.TrackerError)
	}
	if !slices.Equal(tr.links, []string{"XY-4538 related DEV-137"}) {
		t.Errorf("links = %v, want the kept question linked to the other tickets", tr.links)
	}
}

// finding is a tracker that already has an open question for decision 1.
type finding struct {
	fakeTracker
	asked []string
}

func (f *finding) FindQuestion(_ context.Context, q tracker.Query, marker string) (tracker.Ticket, error) {
	f.asked = append(f.asked, q.Team+" "+marker)
	if marker == Marker(1) {
		return tracker.Ticket{Key: "XY-4065", URL: "https://jira/XY-4065"}, nil
	}
	return tracker.Ticket{}, fmt.Errorf("find %s: %w", marker, tracker.ErrNotFound)
}

func TestAnExistingMarkedQuestionIsReused(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, _ := File(ctx, st, run44(run.ID))
	other, _ := File(ctx, st, run44(run.ID))
	tr := &finding{}
	if _, err := FileQuestions(ctx, st, tr, tracker.Query{Team: "XY"}, openOf(t, st), Filing{}); err != nil {
		t.Fatalf("FileQuestions: %v", err)
	}
	got, _ := st.PersonDecisionByID(ctx, d.ID)
	if got.TrackerKey != "XY-4065" || got.TrackerURL == "" {
		t.Fatalf("decision 1 = %+v, want the marked question XY-4065 linked", got)
	}
	if len(tr.filed) != 1 || tr.filed[0].Marker != Marker(other.ID) {
		t.Fatalf("filed %+v, want only decision %d's question, carrying its marker", tr.filed, other.ID)
	}
	if !slices.Contains(tr.links, "XY-4065 blocks DEV-138") || !slices.Contains(tr.links, "XY-4065 related DEV-137") {
		t.Errorf("links = %v, want the reused question linked as a filed one would be", tr.links)
	}
}

func TestAFailingCreateIsRetriedWithBackoffThenStops(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, _ := File(ctx, st, run44(run.ID))
	tr := &counting{fakeTracker: fakeTracker{fileErr: errors.New("jira is down")}}
	t0 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	steps := []struct {
		after time.Duration
		tries int
	}{
		{0, 1},
		{30 * time.Second, 1}, // backing off
		{time.Minute, 2},
		{4 * time.Minute, 2}, // the second wait is longer
		{5 * time.Minute, 3},
		{time.Hour, 3}, // tries spent: left to a person
		{24 * time.Hour, 3},
	}
	for _, s := range steps {
		_, _ = FileQuestions(ctx, st, tr, tracker.Query{Team: "XY"}, openOf(t, st), Filing{Now: t0.Add(s.after)})
		if tr.tries != s.tries {
			t.Fatalf("after %v: %d tries, want %d", s.after, tr.tries, s.tries)
		}
	}
	got, _ := st.PersonDecisionByID(ctx, d.ID)
	if got.TrackerAttempts != MaxFilingAttempts || !strings.Contains(got.TrackerError, "jira is down") || got.TrackerKey != "" {
		t.Fatalf("decision = attempts %d, error %q; want %d and the error kept for the inbox", got.TrackerAttempts, got.TrackerError, MaxFilingAttempts)
	}
	// A person asking tries once more.
	_, _ = FileQuestions(ctx, st, tr, tracker.Query{Team: "XY"}, openOf(t, st), Filing{Now: t0.Add(25 * time.Hour), Force: true})
	if tr.tries != 4 {
		t.Errorf("%d tries after a person asked, want 4", tr.tries)
	}
}

// counting counts every try to file a question.
type counting struct {
	fakeTracker
	tries int
}

func (c *counting) FileQuestion(ctx context.Context, q tracker.Question) (tracker.Ticket, error) {
	c.tries++
	return c.fakeTracker.FileQuestion(ctx, q)
}

func TestFilingStopsWhenNotAllowed(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	for range 3 {
		if _, err := File(ctx, st, run44(run.ID)); err != nil {
			t.Fatal(err)
		}
	}
	tr := &fakeTracker{}
	budget := 1
	allow := func() bool {
		budget--
		return budget >= 0
	}
	res, err := FileQuestions(ctx, st, tr, tracker.Query{Team: "XY"}, openOf(t, st), Filing{Allow: allow})
	if err != nil {
		t.Fatalf("FileQuestions: %v", err)
	}
	if len(tr.filed) != 1 || !slices.Equal(res.Keys, []string{"DEV-201"}) || !res.Capped {
		t.Fatalf("filed %d, result %+v; want one filed and the rest held back by the cap", len(tr.filed), res)
	}
	for _, d := range openOf(t, st)[1:] {
		if d.TrackerAttempts != 0 {
			t.Errorf("decision %d counts %d failed tries, want none: the cap is not a failure", d.ID, d.TrackerAttempts)
		}
	}
}
