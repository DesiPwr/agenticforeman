package commandtracker

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func TestListReadyByKeys(t *testing.T) {
	tr, _ := open(t, "",
		fakeTicket{Key: "J-1", Title: "picked", Description: criteria, Status: "Todo", Project: "Pay"},
		fakeTicket{Key: "J-2", Title: "not picked", Description: criteria, Status: "Todo", Project: "Pay"},
		fakeTicket{Key: "J-3", Title: "building", Description: criteria, Status: "In Progress", Project: "Pay"},
		fakeTicket{Key: "K-7", Title: "elsewhere", Description: criteria, Status: "Todo", Project: "Other"},
	)
	q := tracker.Query{Team: "J", Project: "Pay", State: "Todo", Keys: []string{"K-7", "J-1", "J-3", "J-404"}}
	set, err := tr.ListReady(context.Background(), q)
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	var ready []string
	for _, r := range set.Ready {
		ready = append(ready, r.Key+"@"+r.Project)
	}
	if !slices.Equal(ready, []string{"K-7@Other", "J-1@Pay"}) {
		t.Errorf("ready = %v, want [K-7@Other J-1@Pay]", ready)
	}
	var left []string
	for _, h := range set.LeftOut {
		left = append(left, h.Key+": "+h.Reason)
	}
	want := []string{`J-3: it is in "In Progress", not "Todo"`, "J-404: " + tracker.ReasonUnreadable}
	if !slices.Equal(left, want) {
		t.Errorf("left out = %v, want %v", left, want)
	}
}
