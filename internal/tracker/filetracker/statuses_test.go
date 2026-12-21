package filetracker

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.StatusLister = (*Tracker)(nil)

func TestStatuses(t *testing.T) {
	tr, _ := open(t)
	got, err := tr.Statuses(context.Background(), "any team")
	if err != nil {
		t.Fatalf("Statuses: %v", err)
	}
	if want := testConfig().Statuses; !slices.Equal(got, want) {
		t.Errorf("Statuses = %q, want %q", got, want)
	}
	got[0] = "changed"
	if again, _ := tr.Statuses(context.Background(), ""); again[0] != "Todo" {
		t.Error("changing the returned list changed the tracker's statuses")
	}
}
