package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// deniedEvent records, as the driver does, that an agent of DEV-1 was
// refused tool as not granted.
func deniedEvent(t *testing.T, r *rig, agent, tool string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"agent": agent, "ticket": "DEV-1", "kind": runtime.EventToolDenied, "tool": tool,
		"text": "Claude requested permissions to use " + tool + ", but you haven't granted it yet."})
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: EventAgentToolDenied,
		Subject: agent, Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// A builder refused a pack tool as not granted stalls with a
// reason naming the tool and saying it was not granted, so the operator
// does not read it as the service being down. A later stall names only
// what was refused since the last one, and another ticket's refusal is
// not this one's.
func TestAStallNamesTheToolTheAgentWasNotGranted(t *testing.T) {
	t.Parallel()
	r, a := stallRig(t, plan.StallRetry, plan.StallRetry)
	r.builder.scripts["DEV-1"] = []turn{{text: blockedReport}, {text: blockedReport}}
	deniedEvent(t, r, "builder-DEV-1", "mcp__pg__query")
	deniedEvent(t, r, "reviewer-DEV-1", "mcp__pg__query")
	other, _ := json.Marshal(map[string]any{"agent": "builder-DEV-9", "ticket": "DEV-9", "tool": "mcp__docs__search"})
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: EventAgentToolDenied,
		Subject: "builder-DEV-9", Body: string(other)}); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	stalls := a.stallsSeen()
	if len(stalls) != 1 {
		t.Fatalf("stalls put to the architect = %+v, want one", stalls)
	}
	reason := stalls[0].Reason
	if !strings.Contains(reason, "mcp__pg__query was refused as not granted") || strings.Count(reason, "mcp__pg__query") != 1 {
		t.Errorf("stall reason = %q, want it to name mcp__pg__query once, refused as not granted", reason)
	}
	if strings.Contains(reason, "unreachable") || strings.Contains(reason, "mcp__docs__search") {
		t.Errorf("stall reason = %q, want no unreachable service and no other ticket's tool", reason)
	}
	if c := strings.Join(r.tracker.commentsOn("DEV-1"), "\n"); !strings.Contains(c, "mcp__pg__query was refused as not granted") {
		t.Errorf("comments = %q, want the stall naming the tool not granted", c)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventStalled)
	if err != nil || len(evs) != 2 {
		t.Fatalf("stalled events = %d, %v; want 2", len(evs), err)
	}
	if strings.Contains(evs[1].Body, "mcp__pg__query") {
		t.Errorf("second stall = %s, want no tool refused before the first", evs[1].Body)
	}
}
