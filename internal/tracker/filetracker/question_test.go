package filetracker

import (
	"context"
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A question is kept under its parent. Ticket files name no people, so it
// has no assignee.
func TestFileQuestionUnderAParent(t *testing.T) {
	tr, _ := open(t)
	epic, story := create(t, tr, "Epic", criteria, 1), create(t, tr, "Story", criteria, 1)
	got, err := tr.FileQuestion(context.Background(), tracker.Question{
		Project: "P", Status: "Todo", Summary: "Q: Which currency?", Context: "Unsaid.",
		Options: []string{"Euro"}, Source: "review.md", Blocks: story.Key, Parent: epic.Key,
	})
	if err != nil || got.Parent != epic.Key || !got.Unassigned {
		t.Errorf("FileQuestion = %+v, %v; want it under %s, assigned to nobody", got, err, epic.Key)
	}
}

func TestFindQuestion(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	story := create(t, tr, "Story", criteria, 1)
	file := func(marker string) tracker.Ticket {
		t.Helper()
		q, err := tr.FileQuestion(ctx, tracker.Question{
			Project: "P", Status: "Todo", Summary: "Q: Which currency?", Context: "Unsaid.",
			Options: []string{"Euro"}, Source: "review.md", Blocks: story.Key, Marker: marker,
		})
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	done := file("afm-decision-8")
	if err := tr.MoveTo(ctx, done.Key, "Done"); err != nil {
		t.Fatal(err)
	}
	file("afm-decision-80")
	open := file("afm-decision-8")
	q := tracker.Query{Project: "P"}
	got, err := tr.FindQuestion(ctx, q, "afm-decision-8")
	if err != nil || got.Key != open.Key {
		t.Fatalf("FindQuestion = %+v, %v; want the open %s", got, err, open.Key)
	}
	if _, err := tr.FindQuestion(ctx, q, "afm-decision-9"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("FindQuestion for an unmarked decision = %v, want ErrNotFound", err)
	}
	if _, err := tr.FindQuestion(ctx, tracker.Query{Project: "Other"}, "afm-decision-8"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("FindQuestion in another project = %v, want ErrNotFound", err)
	}
}
