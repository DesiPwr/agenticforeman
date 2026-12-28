package githubtracker

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func TestMoveToSwapsLabelsAndClosesAndReopens(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		from       fakeIssue
		target     string
		wantState  string
		wantReason string
		wantLabels []string
	}{
		{"ready to building", fakeIssue{labels: []string{"bug", "status: Todo"}}, "In Progress", "open", "", []string{"bug", "status: In Progress"}},
		{"a stray second status label goes", fakeIssue{labels: []string{"status: Todo", "status: In Review"}}, "In Progress", "open", "", []string{"status: In Progress"}},
		{"no status to ready", fakeIssue{}, "Todo", "open", "", []string{"status: Todo"}},
		{"review to done closes as completed", fakeIssue{labels: []string{"status: In Review", "bug"}}, "Done", "closed", "completed", []string{"bug"}},
		{"a closed status closes as not planned", fakeIssue{labels: []string{"status: Todo"}}, "Won't Do", "closed", "not_planned", []string{}},
		{"done to QA failed reopens", fakeIssue{state: "closed", reason: "completed"}, "QA Failed", "open", "", []string{"status: QA Failed"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFake()
			tc.from.title = "T"
			n := f.add(tc.from)
			tr := newTracker(t, f)
			if err := tr.MoveTo(context.Background(), tr.Key(n), tc.target); err != nil {
				t.Fatalf("MoveTo: %v", err)
			}
			is := f.issue(n)
			if is.state != tc.wantState || is.reason != tc.wantReason || !slices.Equal(is.labels, tc.wantLabels) {
				t.Errorf("issue is %s (%s) with %q; want %s (%s) with %q", is.state, is.reason, is.labels, tc.wantState, tc.wantReason, tc.wantLabels)
			}
			got, _ := tr.Get(context.Background(), tr.Key(n))
			if got.Status != tc.target {
				t.Errorf("reads back in %q, want %q", got.Status, tc.target)
			}
		})
	}
}

func TestMoveToWhereItIsWritesNothing(t *testing.T) {
	t.Parallel()
	f := newFake()
	n := f.add(fakeIssue{title: "T", labels: []string{"status: Todo"}})
	tr := newTracker(t, f)
	if err := tr.MoveTo(context.Background(), tr.Key(n), "Todo"); err != nil {
		t.Fatal(err)
	}
	if f.count("PATCH") != 0 || f.count("POST") != 0 {
		t.Errorf("wrote %v", f.calls)
	}
	if err := tr.MoveTo(context.Background(), tr.Key(n), " "); err == nil {
		t.Error("MoveTo a blank status succeeded")
	}
}

// A fresh repository has no status labels: the first move makes its label,
// and later ones do not look again.
func TestMoveToMakesAMissingStatusLabelOnce(t *testing.T) {
	t.Parallel()
	f := newFake()
	a := f.add(fakeIssue{title: "A"})
	b := f.add(fakeIssue{title: "B"})
	tr := newTracker(t, f)
	ctx := context.Background()
	for _, n := range []int{a, b} {
		if err := tr.MoveTo(ctx, tr.Key(n), "In Progress"); err != nil {
			t.Fatalf("MoveTo: %v", err)
		}
	}
	if !slices.Contains(f.labels, "status: In Progress") {
		t.Errorf("labels = %v, want status: In Progress made", f.labels)
	}
	if f.count("POST repos/o/r/labels") != 1 || f.count("GET repos/o/r/labels") != 2 {
		t.Errorf("label calls: %v; want it made once and read before and after", f.calls)
	}
}

func TestWritesThatDoNotLandFailTheirReadBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cases := []struct {
		drop string
		do   func(tr *Tracker, a, b int) error
	}{
		{"PATCH issues/n", func(tr *Tracker, a, _ int) error { return tr.MoveTo(ctx, tr.Key(a), "In Review") }},
		{"PATCH issues/n", func(tr *Tracker, a, _ int) error { return tr.MoveTo(ctx, tr.Key(a), "Done") }},
		{"POST labels", func(tr *Tracker, a, _ int) error { return tr.MoveTo(ctx, tr.Key(a), "Brand New") }},
		{"POST issues/comments", func(tr *Tracker, a, _ int) error { return tr.Comment(ctx, tr.Key(a), "hello") }},
		{"PATCH issues/n", func(tr *Tracker, a, _ int) error { return tr.SetDescription(ctx, tr.Key(a), "new") }},
		{"PATCH issues/n", func(tr *Tracker, a, _ int) error {
			return tr.EditCriteria(ctx, tr.Key(a), tracker.CriteriaEdit{Add: []string{"It is fast"}})
		}},
		{"PATCH issues/n", func(tr *Tracker, a, _ int) error {
			return tr.EditRequirements(ctx, tr.Key(a), tracker.RequirementsEdit{Add: []string{"prd#1"}})
		}},
		{"POST issues/dependencies/blocked_by", func(tr *Tracker, a, b int) error { return tr.Link(ctx, tr.Key(a), tr.Key(b), tracker.LinkBlocks) }},
		{"DELETE issues/dependencies/blocked_by", func(tr *Tracker, a, b int) error {
			return tr.Unlink(ctx, tr.Key(b), tr.Key(a), tracker.LinkBlocks)
		}},
		{"POST issues/comments", func(tr *Tracker, a, b int) error { return tr.Link(ctx, tr.Key(a), tr.Key(b), tracker.LinkRelates) }},
		{"DELETE issues/comments", func(tr *Tracker, a, b int) error {
			return tr.Unlink(ctx, tr.Key(a), tr.Key(b), tracker.LinkRelates)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.drop, func(t *testing.T) {
			t.Parallel()
			f := newFake()
			b := f.add(fakeIssue{title: "B"})
			a := f.add(fakeIssue{title: "A", body: criteria, labels: []string{"status: Todo"}, blockedBy: []int{b}})
			if tc.drop == "DELETE issues/comments" {
				f.comments = append(f.comments, fakeComment{id: 1, issue: a, body: relatedBody(b)}, fakeComment{id: 2, issue: b, body: relatedBody(a)})
			}
			f.drop[tc.drop] = true
			tr := newTracker(t, f)
			if err := tc.do(tr, a, b); !errors.Is(err, tracker.ErrReadBack) {
				t.Fatalf("got %v, want ErrReadBack", err)
			}
		})
	}
}

func TestCommentsAndTheirAuthors(t *testing.T) {
	t.Parallel()
	f := newFake()
	n := f.add(fakeIssue{title: "T"})
	f.comments = []fakeComment{{id: 1, issue: n, body: "Answer: 2", user: "ann", at: "2026-03-01T12:00:00Z"}, {id: 2, issue: n + 1, body: "elsewhere"}}
	tr := newTracker(t, f)
	ctx := context.Background()
	if err := tr.Comment(ctx, tr.Key(n), "  PR opened \n"); err != nil {
		t.Fatalf("Comment: %v", err)
	}
	got, err := tr.Comments(ctx, tr.Key(n))
	want := []tracker.Comment{{Author: "ann", Body: "Answer: 2", At: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)},
		{Author: "operator", Body: "  PR opened \n"}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("Comments = %+v, %v; want %+v", got, err, want)
	}
}

func TestEditCriteriaKeepsTheRest(t *testing.T) {
	t.Parallel()
	f := newFake()
	n := f.add(fakeIssue{title: "T", body: criteria})
	tr := newTracker(t, f)
	ctx := context.Background()
	if err := tr.EditCriteria(ctx, tr.Key(n), tracker.CriteriaEdit{Add: []string{"It is fast"}, Remove: []string{"It works"}}); err != nil {
		t.Fatalf("EditCriteria: %v", err)
	}
	got, _ := tr.Get(ctx, tr.Key(n))
	if items := tracker.CriteriaItems(got.Description); !slices.Equal(items, []string{"It is fast"}) || tracker.Narrative(got.Description) == "" {
		t.Errorf("description = %q", got.Description)
	}
	if err := tr.EditRequirements(ctx, tr.Key(n), tracker.RequirementsEdit{Add: []string{"prd@v1#2"}}); err != nil {
		t.Fatalf("EditRequirements: %v", err)
	}
	got, _ = tr.Get(ctx, tr.Key(n))
	if ids := tracker.RequirementsItems(got.Description); !slices.Equal(ids, []string{"prd@v1#2"}) {
		t.Errorf("requirements = %v", ids)
	}
}
