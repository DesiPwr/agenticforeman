package scheduler

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The run keeps what each pull request changed, so its record can say
// after the run whether the pairs the plan held apart overlapped.
func TestTheFilesAPullRequestChangesAreKeptForTheRunsRecord(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.shipper.autoMerge = false
	r.prFiles = &fakePRFiles{shipper: r.shipper, byKey: map[string][]string{"DEV-1": {"lib/a.ts", "docs/a.md"}}}
	done := runAsync(context.Background(), r.scheduler(t, 1))
	waitFor(t, "DEV-1's files kept", func() bool {
		evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventPRFiles)
		return err == nil && len(evs) > 0
	})
	r.shipper.merge("DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs, err := r.store.ListEvents(context.Background(), r.runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := TicketChanges(evs)["DEV-1"]
	if !slices.Equal(got.Files, []string{"lib/a.ts", "docs/a.md"}) {
		t.Errorf("DEV-1 changed %v, want its pull request's files", got.Files)
	}
}

// A conflict the builder cannot resolve holds the ticket for the operator,
// never merged with markers, and the files left in conflict are kept for
// the run's record.
func TestAnUnresolvableConflictIsHeldAndKeptForTheRecord(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	b.conflicts["DEV-1"] = []string{"a.go", "b.go"}
	b.left["DEV-1"] = []string{"a.go", "b.go"}
	b.unresolved["DEV-1"] = []string{"b.go"}
	r.builder.scripts["DEV-1"] = []turn{{text: doneReport}, {text: doneReport}}
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateStalled {
		t.Fatalf("DEV-1 = %q, want held for the operator", got)
	}
	if n, ok := r.shipper.prOf("DEV-1"); ok {
		r.shipper.mu.Lock()
		merged := r.shipper.merged[n]
		r.shipper.mu.Unlock()
		if merged {
			t.Error("DEV-1's pull request merged with a conflict left in it")
		}
	}
	evs, err := r.store.ListEvents(context.Background(), r.runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := TicketChanges(evs)["DEV-1"].Unresolved; !slices.Equal(got, []string{"b.go"}) {
		t.Errorf("unresolved = %v, want b.go", got)
	}
}

func TestTicketChangesReadsTheLatestFilesAndEveryConflict(t *testing.T) {
	t.Parallel()
	at := time.Now()
	evs := []store.Event{
		{Kind: EventPRFiles, Subject: "A-1", Body: `{"head":"h1","files":["a.go"]}`, CreatedAt: at},
		{Kind: EventPRFiles, Subject: "A-1", Body: `{"head":"h2","files":["a.go","b.go"]}`, CreatedAt: at},
		{Kind: EventBaseMerged, Subject: "A-1", Body: `{"merge":1,"base":"x","conflicts":["b.go"],"reviewed":true}`, CreatedAt: at},
		{Kind: EventBaseMerged, Subject: "A-1", Body: `{"merge":2,"base":"y","conflicts":["b.go","c.go"],"reviewed":true}`, CreatedAt: at},
		{Kind: EventConflictsLeft, Subject: "A-2", Body: `{"files":["d.go"]}`, CreatedAt: at},
		{Kind: EventPRFiles, Subject: "A-3", Body: `not json`, CreatedAt: at},
	}
	got := TicketChanges(evs)
	if a := got["A-1"]; !slices.Equal(a.Files, []string{"a.go", "b.go"}) || !slices.Equal(a.Conflicts, []string{"b.go", "c.go"}) {
		t.Errorf("A-1 = %+v, want its latest files and both conflicts", a)
	}
	if a := got["A-2"]; !slices.Equal(a.Unresolved, []string{"d.go"}) {
		t.Errorf("A-2 = %+v, want d.go left in conflict", a)
	}
	if _, ok := got["A-3"]; ok {
		t.Error("a body that does not read gave A-3 changes")
	}
}
