package app

import (
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A check the gate reused shows on the ticket's timeline with who ran it,
// on which commit, and the stack it last ran on when it ran in one.
func TestTimelineShowsAReusedCheckAndItsStack(t *testing.T) {
	at := time.Date(2026, 12, 15, 23, 51, 29, 0, time.UTC)
	evs := []store.Event{
		{RunID: 35, Kind: checkrun.EventReused, Subject: "XY-4817", CreatedAt: at,
			Body: `{"name":"in-stack: afm-dp-targeted","ran":"gate","head":"6b4463c8aa","stack":"afm35-xy-4817, up at 2026-12-15T23:30:00Z (event 812)","by":"gate"}`},
		{RunID: 35, Kind: checkrun.EventReused, Subject: "XY-4817", CreatedAt: at,
			Body: `{"name":"make lint","request":4,"ran":"builder","head":"6b4463c8aa","by":"gate"}`},
	}
	steps := timeline(store.Run{ID: 35}, store.Ticket{Key: "XY-4817"}, evs, at)
	want := []struct{ title, detail string }{
		{"Reused in-stack: afm-dp-targeted",
			"Passed when the gate ran it on 6b4463c in stack afm35-xy-4817, up at 2026-12-15T23:30:00Z (event 812); not run again."},
		{"Reused make lint", "Passed when the builder ran it on 6b4463c; not run again."},
	}
	if len(steps) != len(want) {
		t.Fatalf("steps = %+v; want the two reuses", steps)
	}
	for i, w := range want {
		if s := steps[i]; s.Kind != "review" || s.Title != w.title || s.Detail != w.detail {
			t.Errorf("step %d = %q %q %q; want review %q %q", i, s.Kind, s.Title, s.Detail, w.title, w.detail)
		}
	}
}
