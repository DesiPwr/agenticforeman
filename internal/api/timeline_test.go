package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"
)

// TicketTimeline answers DEV-404 as an unknown ticket, as a real backend
// does.
func (f *fakeBackend) TicketTimeline(_ context.Context, run RunRef, key string) ([]TimelineStep, error) {
	if err := f.record("timeline %s %s", run, key); err != nil {
		return nil, err
	}
	if key == "DEV-404" {
		return nil, fmt.Errorf("ticket %s: %w", key, ErrNotFound)
	}
	at := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	return []TimelineStep{
		{At: at, Kind: "planned", Title: "Run 4 started", Detail: "Epic from its approved plan.", Actor: Actor{Kind: ActorAFM}},
		{At: at, Kind: "build", Title: "Build started", Detail: "builder-DEV-9 started.", Actor: Actor{Kind: ActorAgent, Role: "builder", Name: "builder-DEV-9"}},
	}, nil
}

func TestServerAnswersATicketTimelineWithItsFiveFields(t *testing.T) {
	b := &fakeBackend{}
	ts := newTestServer(t, b)
	got := call(t, ts, "GET", "/tickets/DEV-9/timeline?run=4", "")
	if got.code != http.StatusOK || b.lastCall() != "timeline 4 DEV-9" {
		t.Fatalf("timeline: %d %s, call %q", got.code, got.body, b.lastCall())
	}
	var steps []map[string]any
	if err := json.Unmarshal([]byte(got.body), &steps); err != nil || len(steps) != 2 {
		t.Fatalf("body %s: %v", got.body, err)
	}
	if want := []string{"actor", "at", "detail", "kind", "title"}; !slices.Equal(keysOf(steps[0]), want) {
		t.Errorf("step fields = %v, want exactly %v", keysOf(steps[0]), want)
	}
	if steps[0]["at"] != "2026-11-29T09:00:00Z" {
		t.Errorf("at = %v, want an RFC 3339 time", steps[0]["at"])
	}
	// afm has no role or name; an agent has both.
	if afm, _ := steps[0]["actor"].(map[string]any); !slices.Equal(keysOf(afm), []string{"kind"}) || afm["kind"] != "afm" {
		t.Errorf("afm's actor = %v, want only kind afm", afm)
	}
	agent, _ := steps[1]["actor"].(map[string]any)
	if agent["kind"] != "agent" || agent["role"] != "builder" || agent["name"] != "builder-DEV-9" {
		t.Errorf("builder's actor = %v", agent)
	}
}

func keysOf(m map[string]any) []string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func TestServerAnswersAnUnknownTicketsTimelineWith404(t *testing.T) {
	ts := newTestServer(t, &fakeBackend{})
	if got := call(t, ts, "GET", "/tickets/DEV-404/timeline", ""); got.code != http.StatusNotFound {
		t.Fatalf("unknown ticket: %d %s, want 404", got.code, got.body)
	}
	if got := send(t, ts, "GET", "/tickets/DEV-9/timeline", "", ""); got.code != http.StatusUnauthorized {
		t.Fatalf("no token: %d, want 401", got.code)
	}
}

func TestClientReadsATicketTimeline(t *testing.T) {
	ctx := context.Background()
	b := &fakeBackend{}
	c := newTestClient(t, b, testToken)
	steps, err := c.TicketTimeline(ctx, 4, "DEV-2")
	if err != nil || b.lastCall() != "timeline 4 DEV-2" || len(steps) != 2 || steps[0].Kind != "planned" || steps[0].At.IsZero() ||
		steps[1].Actor != (Actor{Kind: ActorAgent, Role: "builder", Name: "builder-DEV-9"}) {
		t.Fatalf("TicketTimeline = %+v, %v; call %q", steps, err, b.lastCall())
	}
	if _, err := c.TicketTimeline(ctx, Latest, "DEV-404"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown ticket: %v, want ErrNotFound", err)
	}
}
