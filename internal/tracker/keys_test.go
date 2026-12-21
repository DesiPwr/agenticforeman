package tracker

import (
	"reflect"
	"testing"
)

func TestClassifyKeys(t *testing.T) {
	ticket := func(key, status, project string) Ticket {
		return Ticket{Key: key, Status: status, Project: project, Description: withCriteria}
	}
	cands := []Candidate{
		{Ticket: ticket("T-1", "Todo", "Pay")},
		{Ticket: ticket("T-2", "In Progress", "Pay")},
		{Ticket: ticket("O-9", "Todo", "Other")},
		{Ticket: ticket("T-3", "Todo", "Pay"), Blockers: []Blocker{{Key: "T-1"}}},
		{Ticket: Ticket{Key: "T-4", Status: "Todo", Project: "Pay"}},
		{Ticket: ticket("T-5", "Todo", "Pay")},
	}
	got := ClassifyKeys([]string{"O-9", "T-1", "T-2", "T-3", "T-4", "X-1", "T-1"}, "Todo", cands)
	got.Linked = nil // TestClassifyListsEveryLink covers it
	want := ReadySet{
		Ready:   []Ticket{ticket("O-9", "Todo", "Other"), ticket("T-1", "Todo", "Pay")},
		Blocked: []Blocked{{Ticket: ticket("T-3", "Todo", "Pay"), By: []string{"T-1"}}},
		Held:    []Held{{Ticket: Ticket{Key: "T-4", Status: "Todo", Project: "Pay"}, Reason: ReasonNoCriteria}},
		LeftOut: []Held{
			{Ticket: ticket("T-2", "In Progress", "Pay"), Reason: `it is in "In Progress", not "Todo"`},
			{Ticket: Ticket{Key: "X-1"}, Reason: ReasonUnreadable},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ClassifyKeys\n got %+v\nwant %+v", got, want)
	}
}

func TestQueryKeyed(t *testing.T) {
	if (Query{Project: "Pay"}).Keyed() {
		t.Error("a project query reads as keyed")
	}
	if !(Query{Keys: []string{"T-1"}}).Keyed() {
		t.Error("a keyed query does not read as keyed")
	}
}
