package app

import (
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket's timeline says when afm merge stopped its round, and when a
// round ended on its pull request's merge without pushing.
func TestTimelineSaysARoundStoppedOrEndedForItsMerge(t *testing.T) {
	tests := []struct {
		name string
		e    store.Event
		want []string
	}{
		{"stopped", store.Event{Kind: scheduler.EventStoppedForMerge, Body: `{"by":"naresh","running":"CI fix round 1","asked":4,"stopped":true}`},
			[]string{"Stopped for the merge", "naresh", "afm merge --stop-running", "CI fix round 1"}},
		{"nothing to stop", store.Event{Kind: scheduler.EventStoppedForMerge, Body: `{"by":"naresh","running":"CI fix round 1","asked":4}`},
			[]string{"had ended"}},
		{"ended on the merge", store.Event{Kind: scheduler.EventEndedOnMerge, Body: "pull request #8 merged while afm was working on it"},
			[]string{"Ended on the merge", "#8 merged"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, ok := describe(tt.e, readBody(tt.e.Body), true)
			if !ok {
				t.Fatal("the timeline leaves it out")
			}
			for _, want := range tt.want {
				if !strings.Contains(s.Title+" "+s.Detail, want) {
					t.Errorf("step %+v lacks %q", s, want)
				}
			}
		})
	}
}
