package filetracker

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var (
	_ tracker.CommentLister     = (*Tracker)(nil)
	_ tracker.DescriptionWriter = (*Tracker)(nil)
)

func TestSetDescription(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	tk := create(t, tr, "Rewrite me", criteria, 0)
	want := tracker.ReplaceCriteria(tk.Description, "* It lists every invoice\n* It names who paid")
	if err := tr.SetDescription(ctx, tk.Key, want); err != nil {
		t.Fatalf("SetDescription: %v", err)
	}
	got, err := tr.Get(ctx, tk.Key)
	if err != nil {
		t.Fatal(err)
	}
	if got.Description != want || got.Title != "Rewrite me" {
		t.Errorf("ticket = %+v, want the new description and the title kept", got)
	}
	if err := tr.SetDescription(ctx, "T-99", want); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestComments(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	tk := create(t, tr, "Talk about me", criteria, 0)
	if got, err := tr.Comments(ctx, tk.Key); err != nil || len(got) != 0 {
		t.Fatalf("Comments before any = %+v, %v; want none", got, err)
	}
	for _, body := range []string{"PR opened", "Answer: 2\nkeep it small"} {
		if err := tr.Comment(ctx, tk.Key, body); err != nil {
			t.Fatal(err)
		}
	}
	got, err := tr.Comments(ctx, tk.Key)
	if err != nil {
		t.Fatalf("Comments: %v", err)
	}
	want := []tracker.Comment{{Body: "PR opened"}, {Body: "Answer: 2\nkeep it small"}}
	if !slices.Equal(got, want) {
		t.Errorf("Comments = %+v, want %+v", got, want)
	}
	if _, err := tr.Comments(ctx, "T-99"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}
