package commandtracker

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.RequirementsWriter = (*Tracker)(nil)

const withClauses = "Users.\n\n## Acceptance criteria\n\n* A\n\n## Requirements\n\n* gap@v1#7.s8\n* gap@v1#7.s9\n"

func TestEditRequirementsWritesTheListThroughSetRequirements(t *testing.T) {
	tr, path := open(t, "", fakeTicket{Key: "J-1", Title: "Users", Description: withClauses, Status: "Todo"})
	edit := tracker.RequirementsEdit{Remove: []string{"gap@v1#7.s9"}, Add: []string{"gap@v1#7.s1"}}
	if err := tr.EditRequirements(context.Background(), "J-1", edit); err != nil {
		t.Fatalf("EditRequirements: %v", err)
	}
	desc := readState(t, path).Tickets[0].Description
	if got, want := tracker.RequirementsItems(desc), []string{"gap@v1#7.s8", "gap@v1#7.s1"}; !slices.Equal(got, want) {
		t.Errorf("requirements = %q, want %q", got, want)
	}
	if got := tracker.CriteriaItems(desc); !slices.Equal(got, []string{"A"}) {
		t.Errorf("criteria = %q, want them kept", got)
	}
}

// Setting criteria keeps the Requirements section after them.
func TestEditCriteriaKeepsTheRequirements(t *testing.T) {
	tr, path := open(t, "", fakeTicket{Key: "J-1", Title: "Users", Description: withClauses, Status: "Todo"})
	if err := tr.EditCriteria(context.Background(), "J-1", tracker.CriteriaEdit{Add: []string{"B"}}); err != nil {
		t.Fatal(err)
	}
	if got := tracker.RequirementsItems(readState(t, path).Tickets[0].Description); len(got) != 2 {
		t.Errorf("requirements = %q, want both kept", got)
	}
}

func TestEditRequirementsThatDoesNotLandIsAReadBackError(t *testing.T) {
	tr, _ := open(t, "drop", fakeTicket{Key: "J-1", Title: "Users", Description: withClauses, Status: "Todo"})
	err := tr.EditRequirements(context.Background(), "J-1", tracker.RequirementsEdit{Add: []string{"gap@v1#7.s1"}})
	if !errors.Is(err, tracker.ErrReadBack) {
		t.Fatalf("EditRequirements = %v, want ErrReadBack", err)
	}
}

func TestEditRequirementsOnAProgramWithoutSetRequirementsIsUnsupported(t *testing.T) {
	tr, _ := open(t, "norequirements", fakeTicket{Key: "J-1", Title: "Users", Description: withClauses, Status: "Todo"})
	err := tr.EditRequirements(context.Background(), "J-1", tracker.RequirementsEdit{Add: []string{"gap@v1#7.s1"}})
	if !errors.Is(err, tracker.ErrUnsupported) {
		t.Fatalf("EditRequirements = %v, want ErrUnsupported", err)
	}
}
