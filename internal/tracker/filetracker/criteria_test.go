package filetracker

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.CriteriaWriter = (*Tracker)(nil)

func TestEditCriteria(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	story := create(t, tr, "Story", "Intro.\n\n## Acceptance criteria\n\n* One\n* Two\n", 1)
	if err := tr.EditCriteria(ctx, story.Key, tracker.CriteriaEdit{Remove: []string{"One"}, Add: []string{"Three"}}); err != nil {
		t.Fatalf("EditCriteria: %v", err)
	}
	got, err := tr.Get(ctx, story.Key)
	if err != nil {
		t.Fatal(err)
	}
	if items := tracker.CriteriaItems(got.Description); !slices.Equal(items, []string{"Two", "Three"}) {
		t.Errorf("criteria = %q, want [Two Three]", items)
	}
	if err := tr.EditCriteria(ctx, story.Key, tracker.CriteriaEdit{Remove: []string{"Nine"}}); !errors.Is(err, tracker.ErrNoCriterion) {
		t.Errorf("no match err = %v, want ErrNoCriterion", err)
	}
}

func TestCreateUnderAParent(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	epic := create(t, tr, "Epic", criteria, 1)
	child, err := tr.Create(ctx, tracker.NewTicket{Project: "P", Title: "Child", Description: criteria, Parent: epic.Key})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, err := tr.Get(ctx, child.Key)
	if err != nil || got.Parent != epic.Key {
		t.Errorf("Get() = %+v, %v, want parent %s", got, err, epic.Key)
	}
}
