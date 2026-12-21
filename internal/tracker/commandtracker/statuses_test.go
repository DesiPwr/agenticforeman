package commandtracker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.StatusLister = (*Tracker)(nil)

func TestStatuses(t *testing.T) {
	tr, _ := open(t, "")
	got, err := tr.Statuses(context.Background(), "J")
	if err != nil {
		t.Fatalf("Statuses: %v", err)
	}
	if want := []string{"Todo", "In Progress", "In Review", "Done"}; !slices.Equal(got, want) {
		t.Errorf("Statuses = %q, want %q", got, want)
	}
}

func TestStatusesRefuses(t *testing.T) {
	tests := []struct {
		mode, team, want string
		notFound         bool
	}{
		{mode: "", team: "NOPE", want: "NOPE", notFound: true},
		{mode: "nostatuses", team: "J", want: `"statuses"`},
		{mode: "refuse", team: "J", want: "forbidden"},
	}
	for _, tt := range tests {
		t.Run(tt.mode+tt.team, func(t *testing.T) {
			tr, _ := open(t, tt.mode)
			_, err := tr.Statuses(context.Background(), tt.team)
			if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "statuses") {
				t.Fatalf("Statuses = %v, want an error naming statuses and %s", err, tt.want)
			}
			if errors.Is(err, tracker.ErrNotFound) != tt.notFound {
				t.Errorf("Statuses error %v: ErrNotFound is %v, want %v", err, !tt.notFound, tt.notFound)
			}
		})
	}
}
