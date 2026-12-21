package checkrun

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket Skip names is left alone: its worktree is on a worker machine,
// whose own runner runs its checks. Other tickets run as ever.
func TestRunnerLeavesTheTicketsSkipNames(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.record(t, EventChecks, hostSet(t, Check{Name: "make test", Command: "echo ran"}))
	other := "DEV-2"
	set, err := json.Marshal(hostSet(t, Check{Name: "make test", Command: "echo ran"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.AppendEvent(ctx, store.Event{RunID: r.runID, Kind: EventChecks, Subject: other, Body: string(set)}); err != nil {
		t.Fatal(err)
	}
	r.start(t, Config{Skip: func(_ context.Context, k string) bool { return k == key }})
	skipped := r.record(t, EventRequested, ask("make test"))
	q, err := json.Marshal(ask("make test"))
	if err != nil {
		t.Fatal(err)
	}
	ran, err := r.st.AppendEvent(ctx, store.Event{RunID: r.runID, Kind: EventRequested, Subject: other, Body: string(q)})
	if err != nil {
		t.Fatal(err)
	}
	awaitState(t, "the other ticket's check to finish", func() bool {
		_, ok, err := Finished(ctx, r.st, r.runID, other, ran.ID)
		return err == nil && ok
	})
	if _, ok, _ := StartedOf(ctx, r.st, r.runID, key, skipped); ok {
		t.Error("the runner started a check of the ticket it skips")
	}
}
