package commandtracker

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.CommentLister = (*Tracker)(nil)

func TestComments(t *testing.T) {
	tr, _ := open(t, "", fakeTicket{Key: "J-1", Status: "Todo", Comments: []string{"first", "Answer: 1"}})
	got, err := tr.Comments(context.Background(), "J-1")
	if err != nil {
		t.Fatalf("Comments: %v", err)
	}
	want := []tracker.Comment{{Body: "first"}, {Body: "Answer: 1"}}
	if !slices.Equal(got, want) {
		t.Errorf("Comments = %+v, want %+v", got, want)
	}
}
