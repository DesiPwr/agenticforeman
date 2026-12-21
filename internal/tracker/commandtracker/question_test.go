package commandtracker

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// TestCreateKeepsTheKeyWhenTheTitleIsShortened is a past flood: the program cut
// a long title, so the ticket read back with another one. It was made all
// the same, so its key comes back with the error.
func TestCreateKeepsTheKeyWhenTheTitleIsShortened(t *testing.T) {
	tr, _ := open(t, "shorten")
	got, err := tr.Create(context.Background(), tracker.NewTicket{Title: "a title longer than the tracker keeps", Description: criteria})
	if !errors.Is(err, tracker.ErrReadBack) {
		t.Fatalf("Create err = %v, want ErrReadBack", err)
	}
	if got.Key != "J-101" || got.URL == "" {
		t.Errorf("Create = %+v, want J-101 as read back", got)
	}
}

func TestCreateKeepsTheKeyWhenItDoesNotReadBack(t *testing.T) {
	tr, _ := open(t, "drop")
	got, err := tr.Create(context.Background(), tracker.NewTicket{Title: "t", Description: criteria})
	if !errors.Is(err, tracker.ErrReadBack) || got.Key != "J-101" {
		t.Fatalf("Create = %+v, %v; want J-101 and ErrReadBack", got, err)
	}
}

func TestFileQuestionWithAShortenedTitleKeepsTheKey(t *testing.T) {
	tr, path := open(t, "shorten", fakeTicket{Key: "J-1", Status: "Todo"})
	q := question()
	q.Summary = "Q: which of the two ways described here do we take?"
	got, err := tr.FileQuestion(context.Background(), q)
	if !errors.Is(err, tracker.ErrReadBack) || got.Key != "J-101" {
		t.Fatalf("FileQuestion = %+v, %v; want J-101 and ErrReadBack", got, err)
	}
	if blocks := readState(t, path).Tickets[1].Blocks; !slices.Equal(blocks, []string{"J-1"}) {
		t.Errorf("question blocks %v, want [J-1]: it is linked although it read back shortened", blocks)
	}
}

// The program receives the question's parent, assigns the question from it
// and says who has it: somebody, nobody, or, when it was written before
// assignee, nothing.
func TestFileQuestionSendsTheParent(t *testing.T) {
	ann, nobody := "ann", ""
	tests := []struct {
		name       string
		owner      *string
		assignee   string
		unassigned bool
	}{
		{"assigned to the epic's owner", &ann, "ann", false},
		{"nobody owns the epic", &nobody, "", true},
		{"program says nothing", nil, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, path := open(t, "", fakeTicket{Key: "J-1", Status: "Todo"}, fakeTicket{Key: "J-9", Assignee: tt.owner})
			q := question()
			q.Parent = "J-9"
			got, err := tr.FileQuestion(context.Background(), q)
			if err != nil {
				t.Fatalf("FileQuestion: %v", err)
			}
			if sent := readState(t, path).Tickets[2].Parent; sent != "J-9" || got.Parent != "J-9" {
				t.Errorf("parent sent %q, read back %q, want J-9", sent, got.Parent)
			}
			if got.Assignee != tt.assignee || got.Unassigned != tt.unassigned {
				t.Errorf("assignee %q, unassigned %v; want %q, %v", got.Assignee, got.Unassigned, tt.assignee, tt.unassigned)
			}
		})
	}
}

func TestFindQuestion(t *testing.T) {
	marked := criteria + "\n\n" + tracker.MarkerLine("afm-decision-8")
	tr, _ := open(t, "",
		fakeTicket{Key: "J-1", Status: "Done", Project: "P", Description: marked},
		fakeTicket{Key: "J-2", Status: "Todo", Project: "P", Description: criteria + "\n\n" + tracker.MarkerLine("afm-decision-80")},
		fakeTicket{Key: "J-3", Status: "Todo", Project: "P", Description: marked},
	)
	q := tracker.Query{Team: "J", Project: "P"}
	got, err := tr.FindQuestion(context.Background(), q, "afm-decision-8")
	if err != nil || got.Key != "J-3" {
		t.Fatalf("FindQuestion = %+v, %v; want the open J-3, not the done J-1 or J-2 marked for decision 80", got, err)
	}
	if _, err := tr.FindQuestion(context.Background(), q, "afm-decision-9"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("FindQuestion for an unmarked decision = %v, want ErrNotFound", err)
	}
}

// TestFindQuestionUnsupported: a program written before find_question
// replies bad_request, which afm takes as "cannot look", not a failure.
func TestFindQuestionUnsupported(t *testing.T) {
	tr, _ := open(t, "nofind")
	if _, err := tr.FindQuestion(context.Background(), tracker.Query{Team: "J"}, "afm-decision-8"); !errors.Is(err, tracker.ErrUnsupported) {
		t.Errorf("FindQuestion = %v, want ErrUnsupported", err)
	}
}
