package api

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// pulseBackend is a Home whose pulse a test moves on.
type pulseBackend struct {
	homeBackend
	mu    sync.Mutex
	pulse string
}

func (p *pulseBackend) HomePulse(context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pulse, nil
}

func (p *pulseBackend) set(v string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pulse = v
}

// GET /home/events says each time what Home shows may have changed, and
// says nothing while it has not: the page reads Home again on each.
func TestHomeEventsSayWhenHomeChanges(t *testing.T) {
	b := &pulseBackend{homeBackend: homeBackend{&fakeBackend{}}, pulse: "a"}
	ts := newTestServer(t, b)
	r := openStream(t, ts, "/home/events", "")
	// The stream stays quiet at "a" for a few polls, then "b" is one change.
	time.Sleep(30 * time.Millisecond)
	b.set("b")
	id, kind, data := readEvent(t, r)
	if id != "1" || kind != EventHomeChanged {
		t.Fatalf("first event = %s %s, want 1 %s", id, kind, EventHomeChanged)
	}
	var e Event
	if err := json.Unmarshal([]byte(data), &e); err != nil || e.Kind != EventHomeChanged {
		t.Fatalf("data %s: %v", data, err)
	}
	b.set("c")
	if id, _, _ := readEvent(t, r); id != "2" {
		t.Errorf("second change's id = %s, want 2", id)
	}
}

// A server whose backend lays out no Home has no Home stream either.
func TestHomeEventsNotFoundWithoutAHomeBackend(t *testing.T) {
	ts := newTestServer(t, &fakeBackend{})
	if got := call(t, ts, "GET", "/home/events", ""); got.code != 404 {
		t.Errorf("GET /home/events = %d, want 404", got.code)
	}
}

// Home and the epic page carry the epic's activity, with every list []
// rather than null, so the web and the CLI read the same lines.
func TestActivityTravelsWithHomeAndTheEpic(t *testing.T) {
	since := time.Date(2026, 12, 10, 13, 17, 0, 0, time.UTC)
	a := Activity{Now: ActivityLine{Who: WhoAFM, Agent: "architect", Text: "afm's architect is planning 12 tickets", Since: &since},
		Next: ActivityLine{Who: WhoYou, Text: "you approve the plan here"}}
	h := Home{Epics: []HomeEpic{{EpicRow: EpicRow{Epic: "XY-1"}, Activity: a}}}.withLists()
	if h.Epics[0].Activity.Feed == nil {
		t.Error("Home's feed is nil, want []")
	}
	e := Epic{Activity: a}.withLists()
	if e.Activity.Feed == nil {
		t.Error("the epic's feed is nil, want []")
	}
	raw, err := json.Marshal(e.Activity)
	if err != nil {
		t.Fatal(err)
	}
	var back Activity
	if err := json.Unmarshal(raw, &back); err != nil || back.Now.Text != a.Now.Text || back.Next.Who != WhoYou {
		t.Errorf("activity round trip = %+v, %v", back, err)
	}
}
