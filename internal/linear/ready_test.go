package linear

import (
	"reflect"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const withCriteria = "Build it.\n\n## Acceptance criteria\n\n* It works"

func TestClassify(t *testing.T) {
	ticket := func(key string, priority int) tracker.Ticket {
		return tracker.Ticket{Key: key, Priority: priority, Description: withCriteria}
	}
	tests := []struct {
		name       string
		candidates []candidate
		want       tracker.ReadySet
	}{
		{
			name: "priority order, no priority last, then manual order, then number",
			candidates: []candidate{
				{Ticket: ticket("DEV-1", 0), number: 1},
				{Ticket: ticket("DEV-2", 4), number: 2},
				{Ticket: ticket("DEV-3", 1), sortOrder: 5, number: 3},
				{Ticket: ticket("DEV-4", 1), sortOrder: -5, number: 4},
				{Ticket: ticket("DEV-5", 2), number: 6},
				{Ticket: ticket("DEV-6", 2), number: 5},
			},
			want: tracker.ReadySet{Ready: []tracker.Ticket{
				ticket("DEV-4", 1), ticket("DEV-3", 1), ticket("DEV-6", 2),
				ticket("DEV-5", 2), ticket("DEV-2", 4), ticket("DEV-1", 0),
			}},
		},
		{
			name: "blockers and missing criteria keep priority order",
			candidates: []candidate{
				{Ticket: ticket("DEV-10", 2), blockers: []tracker.Blocker{{Key: "DEV-2"}}},
				{Ticket: ticket("DEV-11", 1), blockers: []tracker.Blocker{{Key: "DEV-1", Done: true}}},
				{Ticket: tracker.Ticket{Key: "DEV-20", Priority: 1}},
			},
			want: tracker.ReadySet{
				Ready:   []tracker.Ticket{ticket("DEV-11", 1)},
				Blocked: []tracker.Blocked{{Ticket: ticket("DEV-10", 2), By: []string{"DEV-2"}}},
				Held:    []tracker.Held{{Ticket: tracker.Ticket{Key: "DEV-20", Priority: 1}, Reason: tracker.ReasonNoCriteria}},
			},
		},
		{name: "nothing in the state", want: tracker.ReadySet{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := classify(tt.candidates)
			got.Linked = nil // tracker's TestClassifyListsEveryLink covers it
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("classify() =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}
