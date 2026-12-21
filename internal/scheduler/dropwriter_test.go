package scheduler

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket dropped from its run will never write the
// contract its consumers wait on. DEV-1 writes api and is dropped while
// queued; DEV-2, waiting on api, no longer waits on it, builds against
// what is there, and afm logs the release once.
func TestDroppingAWriterReleasesItsConsumers(t *testing.T) {
	tests := []struct {
		name   string
		frozen bool
		says   string
	}{
		{name: "never frozen", says: "no frozen version: it builds against the base branch as it is"},
		{name: "frozen", frozen: true, says: "keeps api v1, the frozen version, as its base"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, logs := runDroppingTheWriter(t, tt.frozen)
			if builderTook(r, "DEV-1") {
				t.Error("a builder started for DEV-1 after it was dropped")
			}
			if got := r.ticket(t, "DEV-2").State; got != StateDone {
				t.Errorf("DEV-2 = %q, want built to done: nothing waits on a dropped writer", got)
			}
			if brief := briefOf(t, r, "DEV-2"); !tt.frozen && !strings.Contains(brief, "- api: DEV-1 dropped from the run, so will never write it") {
				t.Errorf("DEV-2's brief does not say DEV-1 was dropped:\n%s", brief)
			}
			released := logs.lines("no longer waits on a dropped ticket")
			if len(released) != 1 || !strings.Contains(released[0], tt.says) {
				t.Errorf("logged the release %q, want once, saying %q", released, tt.says)
			}
		})
	}
}

// runDroppingTheWriter runs DEV-0, then DEV-1, which writes api, then
// DEV-2, which uses it, with api frozen at v1 when frozen is set. DEV-1 is
// dropped while it waits its turn, and the run
// is taken to its end; afm's log is returned.
func runDroppingTheWriter(t *testing.T, frozen bool) (*rig, *lockedBuffer) {
	t.Helper()
	ctx := context.Background()
	r := newRig(t, "DEV-0", "DEV-1", "DEV-2")
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	if frozen {
		if _, err := r.store.ProposeContract(ctx, r.runID, "api", "architect", "v1"); err != nil {
			t.Fatal(err)
		}
		if err := r.store.FreezeContract(ctx, r.runID, "api", 1); err != nil {
			t.Fatal(err)
		}
	}
	r.builder.hold = true
	s := r.scheduler(t, 1)
	planned(s, "DEV-0", "DEV-1", "DEV-2")
	logs := &lockedBuffer{}
	s.log = slog.New(slog.NewTextHandler(logs, nil))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := runAsync(ctx, s)
	if got := started(t, r); got != "DEV-0" {
		t.Fatalf("first build = %s, want DEV-0", got)
	}
	waitForTicket(t, r, "DEV-1", StateQueued, WaitBuilder)
	askDrop(t, r, "DEV-1", "not needed")
	isDropped(t, r, "DEV-1", "not needed")
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return r, logs
}
