package filetracker

import (
	"context"
	"reflect"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func TestListReadyByKeys(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	first := create(t, tr, "First", criteria, 4)
	create(t, tr, "Not picked", criteria, 1)
	building := create(t, tr, "Building", criteria, 2)
	if err := tr.MoveTo(ctx, building.Key, "In Progress"); err != nil {
		t.Fatal(err)
	}
	blocker := create(t, tr, "Blocker", criteria, 2)
	blocked := create(t, tr, "Blocked", criteria, 2)
	if err := tr.Link(ctx, blocker.Key, blocked.Key, tracker.LinkBlocks); err != nil {
		t.Fatal(err)
	}
	other, err := tr.Create(ctx, tracker.NewTicket{Project: "Other", Status: "Todo", Title: "Elsewhere", Description: criteria})
	if err != nil {
		t.Fatal(err)
	}

	q := tracker.Query{Team: "T", Project: "P", State: "Todo", Keys: []string{other.Key, first.Key, building.Key, blocked.Key, "T-99"}}
	set, err := tr.ListReady(ctx, q)
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if got, want := keys(set.Ready), []string{other.Key, first.Key}; !reflect.DeepEqual(got, want) {
		t.Errorf("ready = %v, want %v: exactly the picked tickets, in the order picked", got, want)
	}
	if set.Ready[0].Project != "Other" || set.Ready[1].Project != "P" {
		t.Errorf("projects = %q, %q, want Other and P", set.Ready[0].Project, set.Ready[1].Project)
	}
	if len(set.Blocked) != 1 || set.Blocked[0].Key != blocked.Key {
		t.Errorf("blocked = %+v, want %s", set.Blocked, blocked.Key)
	}
	want := []string{building.Key + `: it is in "In Progress", not "Todo"`, "T-99: " + tracker.ReasonUnreadable}
	var got []string
	for _, h := range set.LeftOut {
		got = append(got, h.Key+": "+h.Reason)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("left out = %v, want %v", got, want)
	}
}
