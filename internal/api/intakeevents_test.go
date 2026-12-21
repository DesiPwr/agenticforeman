package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

// IntakeEvents lists the fake's events that name the intake.
func (f *fakeBackend) IntakeEvents(_ context.Context, id, after int64) ([]Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var out []Event
	for _, e := range f.events {
		if e.IntakeID == id && e.ID > after {
			out = append(out, e)
		}
	}
	return out, nil
}

func TestIntakeEventsStreamLive(t *testing.T) {
	b := &fakeBackend{}
	b.addEvent(Event{ID: 1, IntakeID: 3, Kind: EventIntakeStage, Body: `{"stage":"reviewing"}`})
	b.addEvent(Event{ID: 2, IntakeID: 4, Kind: EventIntakeStage, Body: `{"stage":"drafting"}`})
	ts := newTestServer(t, b)
	r := openStream(t, ts, "/intake/3/events", "")
	if id, kind, _ := readEvent(t, r); id != "1" || kind != EventIntakeStage {
		t.Fatalf("first event = %s %s", id, kind)
	}
	b.addEvent(Event{ID: 3, IntakeID: 3, Kind: "agent_text", Subject: "intake-review", Body: `{"text":"reading"}`})
	id, kind, data := readEvent(t, r)
	if id != "3" || kind != "agent_text" {
		t.Fatalf("live event = %s %s, want intake 3's event 3", id, kind)
	}
	var e Event
	if err := json.Unmarshal([]byte(data), &e); err != nil || e.IntakeID != 3 || e.Subject != "intake-review" {
		t.Fatalf("data %s: %v", data, err)
	}
	if got := call(t, ts, "GET", "/intake/x/events", ""); got.code != http.StatusBadRequest {
		t.Errorf("a bad id = %d, want 400", got.code)
	}
	nf := newTestServer(t, &fakeBackend{err: fmt.Errorf("intake 9: %w", ErrNotFound)})
	if got := call(t, nf, "GET", "/intake/9/events", ""); got.code != http.StatusNotFound {
		t.Errorf("an unknown intake = %d, want 404", got.code)
	}
}

// The client follows an intake's events until its callback says stop.
func TestClientWatchIntake(t *testing.T) {
	b := &fakeBackend{}
	b.addEvent(Event{ID: 1, IntakeID: 3, Kind: "agent_text"})
	b.addEvent(Event{ID: 2, IntakeID: 3, Kind: EventIntakeStage, Body: `{"stage":"finished"}`})
	stop := errors.New("stop")
	var seen []int64
	err := newTestClient(t, b, testToken).WatchIntake(context.Background(), 3, 0, func(e Event) error {
		seen = append(seen, e.ID)
		if e.Kind == EventIntakeStage {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || len(seen) != 2 {
		t.Errorf("WatchIntake = %v, saw %v", err, seen)
	}
}
