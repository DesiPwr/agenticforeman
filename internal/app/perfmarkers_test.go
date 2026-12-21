package app

import (
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A run's events are indexed by ticket in one pass: by subject, and by the
// ticket a body names unless the event is the run's own, oldest first.
func TestEventsByTicket(t *testing.T) {
	evs := []store.Event{
		{ID: 1, Subject: "DEV-1", Body: "building"},
		{ID: 2, Subject: "builder-DEV-1", Body: `{"ticket":"DEV-1"}`},
		{ID: 3, Subject: "run", Body: `{"ticket":"DEV-1"}`},
		{ID: 4, Subject: "DEV-2", Body: `{"ticket":"DEV-1"}`},
		{ID: 5, Subject: "DEV-1", Body: `{"ticket":"DEV-1"}`},
		{ID: 6, Subject: "DEV-2", Body: `not json {"ticket":"DEV-1"}`},
		{ID: 7, Subject: "DEV-3", Body: ` {"ticket":"DEV-1"}`},
	}
	got := eventsByTicket(evs)
	ids := func(key string) []int64 {
		var out []int64
		for _, e := range got[key] {
			out = append(out, e.ID)
		}
		return out
	}
	cases := []struct {
		key  string
		want []int64
	}{
		{"DEV-1", []int64{1, 2, 4, 5, 7}},
		{"DEV-2", []int64{4, 6}},
		{"DEV-3", []int64{7}},
		{"DEV-9", nil},
	}
	for _, c := range cases {
		if g := ids(c.key); !slices.Equal(g, c.want) {
			t.Errorf("events of %s = %v, want %v", c.key, g, c.want)
		}
	}
}
