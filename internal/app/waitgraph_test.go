package app

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/waitgraph"
)

// saveGraph writes g as the run's wait graph, as the scheduler does.
func saveGraph(t *testing.T, st *store.Store, runID int64, g *waitgraph.Graph) {
	t.Helper()
	if _, err := st.AppendEvent(context.Background(), store.Event{RunID: runID, Kind: scheduler.EventWaitGraph, Body: g.Encode()}); err != nil {
		t.Fatal(err)
	}
}

// The merge line reads the run's wait graph: DEV-28's words say it waits
// for DEV-40, but the graph says it waits for DEV-31's lease, so it never
// holds DEV-31 in the line.
func TestInOrderTheMergeLineReadsTheWaitGraph(t *testing.T) {
	t.Parallel()
	h := planLineFixture(t, pack.MergeInOrder, screen, nil, []string{"DEV-28", "DEV-31", "DEV-32"})
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateQueued, Waits: "waiting for DEV-40 to merge"})
	g := waitgraph.New()
	g.Add(waitgraph.Edge{From: "DEV-28", To: "DEV-31", Kind: waitgraph.Lease, Says: "waits for DEV-31's lease on screen"})
	saveGraph(t, h.st, h.run.ID, g)
	h.poll(t)
	wantLine(t, h.backendFixture, []int{10}, nil)
}

// afm status shows each waiting ticket's wait as a path in the graph.
func TestStatusShowsWaitPaths(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	for _, tk := range []store.Ticket{
		{RunID: f.run.ID, Key: "DEV-1", State: scheduler.StateBuilding},
		{RunID: f.run.ID, Key: "DEV-2", State: scheduler.StateHeld, Waits: "waiting for DEV-1 to merge"},
	} {
		if err := f.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	g := waitgraph.New()
	g.Add(waitgraph.Edge{From: "DEV-2", To: "DEV-1", Kind: waitgraph.Hold, Says: "waits for DEV-1 to merge"})
	saveGraph(t, f.st, f.run.ID, g)

	st, err := f.b.RunStatus(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.Text, "Wait graph:\n  DEV-2  DEV-2 waits for DEV-1 to merge") {
		t.Errorf("status %q, want DEV-2's wait as a path", st.Text)
	}
}

// afm status names each circular wait afm met and the wait it ended.
func TestStatusShowsCircularWaits(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	broke := "circular wait: XY-4767 waits for the platform.user contract XY-4768 writes to freeze; " +
		"XY-4768 waits for the platform.org contract XY-4767 writes to freeze; " +
		"XY-4767 goes on without waiting for the platform.user contract XY-4768 writes: it is ahead in build order"
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventWaitRefused, Subject: "XY-4767", Body: broke}); err != nil {
		t.Fatal(err)
	}

	st, err := f.b.RunStatus(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.Text, "Circular waits:\n  XY-4767  "+broke+"\n") {
		t.Errorf("status %q, want the circular wait and the wait ended", st.Text)
	}
}
