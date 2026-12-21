package app

import (
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket built on a worker shows every step the conductor recorded,
// each naming the machine and why.
func TestTimelineShowsAWorkerBuild(t *testing.T) {
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	r := store.Run{ID: 3, Epic: "DEV-1"}
	tk := store.Ticket{Key: "DEV-7"}
	ev := func(kind, body string) store.Event {
		at = at.Add(time.Second)
		return store.Event{RunID: 3, Kind: kind, Subject: "DEV-7", Body: body, CreatedAt: at}
	}
	evs := []store.Event{
		ev(conductor.EventGranted, `{"machine":"ann","lease":"L1","task":"build","why":"ann has a free slot"}`),
		ev(conductor.EventPushed, `{"machine":"ann","branch":"afm/dev-7","head":"abc1234def","turn":1}`),
		ev(conductor.EventReviewPlaced, `{"machine":"bob","why":"ann lacks linear"}`),
		ev(conductor.EventRefused, `{"machine":"ann","lease":"L1","what":"push request","why":"the machine does not hold the lease"}`),
		ev(conductor.EventResult, `{"machine":"bob","outcome":"done","head":"abc1234def","why":"built it"}`),
		ev(conductor.EventPROpened, `{"machine":"ann","number":42,"url":"https://github.com/acme/web/pull/42","head":"abc1234def"}`),
	}
	want := []struct{ title, detail string }{
		{"Granted to ann to build", "ann has a free slot"},
		{"ann pushed afm/dev-7", "Builder turn 1 pushed abc1234."},
		{"Review placed on bob", "ann lacks linear"},
		{"Refused ann's push request", "the machine does not hold the lease"},
		{"bob reported done", "built it"},
		{"ann's build opened pull request #42", "https://github.com/acme/web/pull/42"},
	}
	steps := timeline(r, tk, evs, at)
	if len(steps) != len(want) {
		t.Fatalf("got %d steps %+v; want %d", len(steps), steps, len(want))
	}
	for i, w := range want {
		if steps[i].Title != w.title || steps[i].Detail != w.detail || steps[i].Kind != "build" {
			t.Errorf("step %d = %q %q %q; want build %q %q", i, steps[i].Kind, steps[i].Title, steps[i].Detail, w.title, w.detail)
		}
	}
}

// A ticket's next turn moved for plan usage shows on its timeline
// with both machines' figures.
func TestTimelineShowsATurnMovedForPlanUsage(t *testing.T) {
	at := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	why := "its CI fix round moved from conductor at 85% plan usage to ann at 20%, under the 80% limit"
	evs := []store.Event{{RunID: 3, Kind: scheduler.EventUsageMoved, Subject: "DEV-7", CreatedAt: at,
		Body: `{"turn":"CI fix round","from":"conductor","from_usage":0.85,"to":"ann","to_usage":0.2,"limit":0.8,"why":"` + why + `"}`}}
	steps := timeline(store.Run{ID: 3}, store.Ticket{Key: "DEV-7"}, evs, at)
	if len(steps) != 1 {
		t.Fatalf("steps = %+v; want the move", steps)
	}
	if s := steps[0]; s.Kind != "build" || s.Title != "CI fix round moved to ann for plan usage" || s.Detail != why {
		t.Errorf("step = %q %q %q", s.Kind, s.Title, s.Detail)
	}
}
