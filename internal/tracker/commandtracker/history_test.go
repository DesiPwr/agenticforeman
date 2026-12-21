package commandtracker

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.HistoryReader = (*Tracker)(nil)

// History is the ticket's moves and comments in the order they happened.
func TestHistory(t *testing.T) {
	ctx := context.Background()
	tr, _ := open(t, "", fakeTicket{Key: "J-1", Status: "Todo"})
	if err := tr.MoveTo(ctx, "J-1", "Done"); err != nil {
		t.Fatal(err)
	}
	if err := tr.Comment(ctx, "J-1", "AC-8 failed"); err != nil {
		t.Fatal(err)
	}
	if err := tr.MoveTo(ctx, "J-1", "QA Failed"); err != nil {
		t.Fatal(err)
	}
	got, err := tr.History(ctx, "J-1")
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	want := []tracker.Activity{
		{Moved: "Done"}, {Comment: tracker.Comment{Author: "fake", Body: "AC-8 failed"}}, {Moved: "QA Failed"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("History = %+v, want %+v", got, want)
	}
}

func TestHistoryNotFound(t *testing.T) {
	tr, _ := open(t, "")
	if _, err := tr.History(context.Background(), "J-404"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("History = %v, want ErrNotFound", err)
	}
}

// A program written before history replies bad_request: afm plans as
// before, so it is unsupported rather than a failure.
func TestHistoryUnsupported(t *testing.T) {
	tr, _ := open(t, "nohistory", fakeTicket{Key: "J-1", Status: "Todo"})
	if _, err := tr.History(context.Background(), "J-1"); !errors.Is(err, tracker.ErrUnsupported) {
		t.Errorf("History = %v, want ErrUnsupported", err)
	}
}

// A reply with no list is an error, not an empty history.
func TestHistoryWithNoList(t *testing.T) {
	tr, _ := open(t, "nohistorylist", fakeTicket{Key: "J-1", Status: "Todo"})
	if _, err := tr.History(context.Background(), "J-1"); err == nil {
		t.Error("History of a reply with no list succeeded, want an error")
	}
}
