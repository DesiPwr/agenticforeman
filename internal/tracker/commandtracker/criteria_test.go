package commandtracker

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.CriteriaWriter = (*Tracker)(nil)

const twoCriteria = "Chargebacks.\n\n## Acceptance criteria\n\n* A chargeback is recorded\n* The “Search” route finds it\n"

func TestEditCriteriaWritesTheListThroughSetCriteria(t *testing.T) {
	tr, path := open(t, "", fakeTicket{Key: "J-1", Title: "Chargebacks", Description: twoCriteria, Status: "Todo"})
	edit := tracker.CriteriaEdit{Remove: []string{`The "Search" route  finds it`}, Add: []string{"It is fast"}}
	if err := tr.EditCriteria(context.Background(), "J-1", edit); err != nil {
		t.Fatalf("EditCriteria: %v", err)
	}
	got := tracker.CriteriaItems(readState(t, path).Tickets[0].Description)
	if want := []string{"A chargeback is recorded", "It is fast"}; !slices.Equal(got, want) {
		t.Errorf("criteria = %q, want %q", got, want)
	}
}

func TestEditCriteriaWithNoMatchWritesNothing(t *testing.T) {
	tr, path := open(t, "", fakeTicket{Key: "J-1", Title: "Chargebacks", Description: twoCriteria, Status: "Todo"})
	err := tr.EditCriteria(context.Background(), "J-1", tracker.CriteriaEdit{Remove: []string{"Not on the ticket"}})
	if !errors.Is(err, tracker.ErrNoCriterion) {
		t.Fatalf("EditCriteria = %v, want ErrNoCriterion", err)
	}
	if got := readState(t, path).Tickets[0].Description; got != twoCriteria {
		t.Errorf("description = %q, want it untouched", got)
	}
}

func TestEditCriteriaThatDoesNotLandIsAReadBackError(t *testing.T) {
	tr, _ := open(t, "drop", fakeTicket{Key: "J-1", Title: "Chargebacks", Description: twoCriteria, Status: "Todo"})
	err := tr.EditCriteria(context.Background(), "J-1", tracker.CriteriaEdit{Add: []string{"It is fast"}})
	if !errors.Is(err, tracker.ErrReadBack) {
		t.Fatalf("EditCriteria = %v, want ErrReadBack", err)
	}
}

func TestEditCriteriaOnAProgramWithoutSetCriteriaIsUnsupported(t *testing.T) {
	tr, _ := open(t, "nocriteria", fakeTicket{Key: "J-1", Title: "Chargebacks", Description: twoCriteria, Status: "Todo"})
	err := tr.EditCriteria(context.Background(), "J-1", tracker.CriteriaEdit{Add: []string{"It is fast"}})
	if !errors.Is(err, tracker.ErrUnsupported) {
		t.Fatalf("EditCriteria = %v, want ErrUnsupported", err)
	}
}

func TestCreateUnderAParent(t *testing.T) {
	tr, path := open(t, "", fakeTicket{Key: "J-1", Title: "Epic", Status: "Todo"})
	got, err := tr.Create(context.Background(), tracker.NewTicket{Team: "J", Title: "Child", Description: criteria, Parent: "J-1"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got.Parent != "J-1" {
		t.Errorf("created parent = %q, want J-1", got.Parent)
	}
	if st := readState(t, path); st.Tickets[1].Parent != "J-1" {
		t.Errorf("stored parent = %q, want J-1", st.Tickets[1].Parent)
	}
}
