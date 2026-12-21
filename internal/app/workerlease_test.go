package app

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/worker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// A worker whose lease is taken back and given to another machine stops
// its work, is refused every push and report under the old lease, and no
// second pull request opens: the new holder's is the only one.
func TestAWorkerWhoseLeaseWasReassignedIsRefused(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	f := newFlow(ctx, t, "ann", "bob")
	ann := &quietClaude{file: "ann.txt", hold: make(chan struct{}), started: make(chan struct{}), stopped: make(chan error, 1)}
	f.startWorker(ctx, "ann", ann)
	first := f.build(ctx, "ann")
	select {
	case <-ann.started:
	case <-ctx.Done():
		t.Fatal("ann's builder never started")
	}
	old := f.leaseOf(ctx, "ann")
	if err := f.b.desk().Revoke(ctx, old.ID, "reassigned to bob"); err != nil {
		t.Fatal(err)
	}
	if b := <-first; !errors.Is(b.err, conductor.ErrLeaseRevoked) {
		t.Fatalf("ann's build ended %v; want its lease taken back", b.err)
	}
	select {
	case <-ann.stopped:
	case <-ctx.Done():
		t.Fatal("ann's builder went on after the conductor took its lease back")
	}

	f.startWorker(ctx, "bob", &quietClaude{file: "bob.txt"})
	b := <-f.build(ctx, "bob")
	if b.err != nil {
		t.Fatalf("bob's build: %v", b.err)
	}

	// Under the old lease, ann is refused a push and a report over the wire.
	c := worker.NewClient(f.ts.URL, "ann", bearer(conductorToken), nil)
	if err := c.Push(ctx, &workerproto.PushRequest{Lease: old.ID, Ticket: "DEV-7", Branch: "afm/dev-7"}); !errors.Is(err, worker.ErrLease) {
		t.Errorf("push under the old lease: %v; want refused", err)
	}
	head := flowGit(t, f.remote, "rev-parse", "refs/heads/afm/dev-7")
	if err := c.Result(ctx, &workerproto.Result{Lease: old.ID, Ticket: "DEV-7", Branch: "afm/dev-7",
		Outcome: workerproto.OutcomeDone, Head: head}); !errors.Is(err, worker.ErrLease) {
		t.Errorf("report under the old lease: %v; want refused", err)
	}
	if f.prs.count() != 1 || b.pr.Number != 41 {
		t.Errorf("%d pull requests opened, bob's %+v; want bob's #41 the only one", f.prs.count(), b.pr)
	}
	flowGit(t, f.remote, "cat-file", "-e", head+":bob.txt")
	if err := exec.CommandContext(ctx, "git", "-C", f.remote, "cat-file", "-e", head+":ann.txt").Run(); err == nil {
		t.Error("ann's work reached the branch after its lease was taken back")
	}
	evs, err := f.st.ListEvents(ctx, f.run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantAnnRefused(t, evs)
}

// wantAnnRefused checks the conductor recorded ann's push and report under
// the old lease as refused, and kept no result of ann's.
func wantAnnRefused(t *testing.T, evs []store.Event) {
	t.Helper()
	var refused []string
	for _, e := range evs {
		wb := readWorker(e.Body)
		switch {
		case e.Kind == conductor.EventRefused && wb.Machine == "ann":
			refused = append(refused, wb.What)
		case e.Kind == conductor.EventResult && wb.Machine == "ann":
			t.Errorf("a result of ann's was recorded after its lease was taken back: %s", e.Body)
		}
	}
	for _, what := range []string{"push request", "result"} {
		if !slices.Contains(refused, what) {
			t.Errorf("the conductor recorded no refused %s of ann's: %v", what, refused)
		}
	}
}
