package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A builder that stalls after one of its pack tools could not reach its
// service has a stall naming the tool, for the architect and the ticket.
// A later stall names only what was unreachable since the last one.
func TestAStallNamesTheBuilderToolThatWasUnreachable(t *testing.T) {
	t.Parallel()
	r, a := stallRig(t, plan.StallRetry, plan.StallRetry)
	r.builder.scripts["DEV-1"] = []turn{{text: blockedReport}, {text: blockedReport}}
	body, _ := json.Marshal(hub.UnreachableBody{Agent: "builder-DEV-1", Ticket: "DEV-1", Tool: "mcp__pg__query",
		Error: "connect ECONNREFUSED 10.0.0.5:5432"})
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: hub.EventToolUnreachable,
		Subject: "DEV-1", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	stalls := a.stallsSeen()
	if len(stalls) != 1 || !strings.Contains(stalls[0].Reason, "mcp__pg__query was unreachable") ||
		!strings.Contains(stalls[0].Reason, "ECONNREFUSED") || !strings.Contains(stalls[0].Reason, "the store has no query for it") {
		t.Fatalf("stalls put to the architect = %+v, want the reason naming the unreachable tool", stalls)
	}
	if c := strings.Join(r.tracker.commentsOn("DEV-1"), "\n"); !strings.Contains(c, "mcp__pg__query was unreachable") {
		t.Errorf("comments = %q, want the stall naming the unreachable tool", c)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventStalled)
	if err != nil || len(evs) != 2 {
		t.Fatalf("stalled events = %d, %v; want 2", len(evs), err)
	}
	if strings.Contains(evs[1].Body, "mcp__pg__query") {
		t.Errorf("second stall = %s, want no tool that was unreachable before the first", evs[1].Body)
	}
}
