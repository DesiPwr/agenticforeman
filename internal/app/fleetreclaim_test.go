package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// A ticket handed to a worker through the desk is granted with its base
// as the worker's clone names it; a take-back ends the build as the
// scheduler's ErrTakenBack, so the scheduler places the ticket again and
// records where it went.
func TestATicketTakenBackThroughTheDeskIsTakenBackForTheScheduler(t *testing.T) {
	ctx := context.Background()
	desk, g, done := handToBox(t)
	if g.Plan.Repo != "o/api" || g.Plan.Base != "main" || g.Plan.Branch != "dev-91-widgets" || len(g.Ticket.Criteria) != 2 {
		t.Errorf("grant = %+v; want the run's repo, base main and two criteria", g)
	}
	if err := desk.Revoke(ctx, g.Lease, "box is offline: no check-in for 3s"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, scheduler.ErrTakenBack) || !strings.Contains(err.Error(), "no check-in") {
		t.Errorf("build = %v; want taken back, saying why", err)
	}
}

// A worker that holds the ticket it was handed through the desk for a
// person ends the build as the scheduler's ErrHeldForPerson, with
// the worker's reason, so the scheduler holds it rather than build it on
// the conductor.
func TestATicketHeldThroughTheDeskIsHeldForTheScheduler(t *testing.T) {
	desk, g, done := handToBox(t)
	if err := desk.Result(context.Background(), "box", &workerproto.Result{Lease: g.Lease, Ticket: g.Ticket.Key,
		Outcome: workerproto.OutcomeHeld, Why: "commits already pushed are out of shape"}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, scheduler.ErrHeldForPerson) || !strings.Contains(err.Error(), "out of shape") {
		t.Errorf("build = %v; want held for a person, saying why", err)
	}
}

// handToBox hands DEV-91 to the online machine box through a desk's
// deskRemote in the background, and gives the desk, the grant box was
// given, and where the build's end arrives.
func handToBox(t *testing.T) (*conductor.Desk, *workerproto.WorkGrant, <-chan error) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-104", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateMachine(ctx, store.Machine{Name: "box", State: store.MachineOnline}); err != nil {
		t.Fatal(err)
	}
	desk := conductor.New(st, conductor.Config{})
	remote := deskRemote{desk: desk, runRepo: "o/api"}
	done := make(chan error, 1)
	go func() {
		_, err := remote.Build(ctx, scheduler.RemoteBuild{Machine: "box", Run: run.ID, Key: "DEV-91", Title: "Widgets",
			Criteria: "- one\n- two\n", Base: "origin/main", Branch: "dev-91-widgets"})
		done <- err
	}()
	var g *workerproto.WorkGrant
	for deadline := time.Now().Add(5 * time.Second); g == nil && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if g, err = desk.Work(ctx, "box", &workerproto.WorkRequest{Machine: "box", Slots: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if g == nil {
		t.Fatal("box got no work")
	}
	return desk, g, done
}

// chooses is a run's placement that chooses one machine for every ticket.
type chooses string

func (c chooses) Place(context.Context, tracker.Ticket) (scheduler.Place, error) {
	return scheduler.Place{Machine: string(c), Why: "it scored best"}, nil
}

// The run's placement keeps a worker only when it is allowed the ticket's
// own repo and has a slot its leases leave free; otherwise the conductor
// builds it, saying why. A choice of the conductor stands.
func TestTheFleetPlacementUsesTheTicketsRepo(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	box, err := st.CreateMachine(ctx, store.Machine{Name: "box", State: store.MachineOnline, Servers: []string{"main"},
		SlotsAllowed: 1, ReposAllowed: []string{"o/api"}})
	if err != nil {
		t.Fatal(err)
	}
	repos := map[string]string{"DEV-2": "o/web"}
	repoOf := func(k string) string {
		if r, ok := repos[k]; ok {
			return r
		}
		return "o/api"
	}
	p := fleetPlacement{next: chooses("box"), placer: fleet.Placer{Store: st, Server: "main"}, repoOf: repoOf}
	if got, _ := p.Place(ctx, tracker.Ticket{Key: "DEV-1"}); got.Machine != "box" || got.Why != "it scored best" {
		t.Errorf("DEV-1 placed on %+v; want box, as the run's placement chose", got)
	}
	if got, _ := p.Place(ctx, tracker.Ticket{Key: "DEV-2"}); got.Machine != scheduler.Conductor || !strings.Contains(got.Why, "box was chosen") {
		t.Errorf("DEV-2 placed on %+v; want the conductor, saying why", got)
	}
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-104", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantMachineLease(ctx, store.MachineLease{RunID: run.ID, Ticket: "DEV-9", MachineID: box.ID}); err != nil {
		t.Fatal(err)
	}
	if got, _ := p.Place(ctx, tracker.Ticket{Key: "DEV-1"}); got.Machine != scheduler.Conductor || !strings.Contains(got.Why, "slots") {
		t.Errorf("with box's one slot leased DEV-1 placed on %+v; want the conductor, saying why", got)
	}
	onConductor := fleetPlacement{next: chooses(scheduler.Conductor), placer: fleet.Placer{Store: st, Server: "main"}, repoOf: repoOf}
	if got, _ := onConductor.Place(ctx, tracker.Ticket{Key: "DEV-1"}); got.Machine != scheduler.Conductor || got.Why != "it scored best" {
		t.Errorf("a choice of the conductor became %+v; want it kept", got)
	}
}

// seesRoom is a run's placement that weighs the room: it chooses the
// conductor while a conductor builder is free, else box, and keeps the
// room it was given.
type seesRoom struct{ got *scheduler.Room }

func (s seesRoom) Place(context.Context, tracker.Ticket) (scheduler.Place, error) {
	return scheduler.Place{Machine: scheduler.Conductor, Why: "no room was weighed"}, nil
}

func (s seesRoom) PlaceIn(_ context.Context, _ tracker.Ticket, room scheduler.Room) (scheduler.Place, error) {
	*s.got = room
	if room.ConductorFree > 0 {
		return scheduler.Place{Machine: scheduler.Conductor, Why: "a conductor builder is free"}, nil
	}
	return scheduler.Place{Machine: "box", Why: "the conductor is busy"}, nil
}

// A server with worker machines wraps the run's placement to
// check each worker's versions and repos, and the run's room reaches the
// placement through both wrappers, so a busy conductor leaves the next
// ticket to a free worker instead of queueing it for its own builder.
func TestTheRunsRoomReachesThePlacementThroughTheFleetsChecks(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if _, err := st.CreateMachine(ctx, store.Machine{Name: "box", State: store.MachineOnline, Servers: []string{"main"},
		SlotsAllowed: 2, ReposAllowed: []string{"o/api"}, AFMVersion: "v1", PackVersion: "p1"}); err != nil {
		t.Fatal(err)
	}
	var got scheduler.Room
	var p scheduler.Placement = link.OnVersions{
		Next:     fleetPlacement{next: seesRoom{got: &got}, placer: fleet.Placer{Store: st, Server: "main"}, repoOf: func(string) string { return "o/api" }},
		Machines: st,
		Versions: func() link.Versions { return link.Versions{AFM: "v1", Pack: "p1"} },
	}
	rp, ok := p.(scheduler.RoomPlacement)
	if !ok {
		t.Fatal("the fleet's placement does not weigh the run's room")
	}
	busy := scheduler.Room{ConductorBusy: 1, WorkerFree: map[string]int{"box": 2}}
	pl, err := rp.PlaceIn(ctx, tracker.Ticket{Key: "DEV-2"}, busy)
	if err != nil || pl.Machine != "box" {
		t.Fatalf("with the conductor busy DEV-2 placed on %+v, %v; want box", pl, err)
	}
	if got.ConductorBusy != 1 || got.WorkerFree["box"] != 2 {
		t.Errorf("the placement weighed %+v; want the run's room", got)
	}
}

// Catching up fast-forwards the conductor's worktree to what the worker
// pushed.
func TestCatchingUpBringsTheWorktreeToTheWorkersPush(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	bare, conductor, worker := filepath.Join(root, "bare.git"), filepath.Join(root, "conductor"), filepath.Join(root, "worker")
	gitIn(t, root, "init", "-q", "--bare", "-b", "main", bare)
	gitIn(t, root, "clone", "-q", bare, conductor)
	gitIn(t, conductor, "commit", "-q", "--allow-empty", "-m", "base")
	gitIn(t, conductor, "push", "-q", "origin", "HEAD:refs/heads/main")
	gitIn(t, conductor, "checkout", "-q", "-b", "dev-1")
	gitIn(t, root, "clone", "-q", bare, worker)
	gitIn(t, worker, "checkout", "-q", "-b", "dev-1")
	if err := os.WriteFile(filepath.Join(worker, "w.txt"), []byte("built on box\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, worker, "add", "w.txt")
	gitIn(t, worker, "commit", "-q", "-m", "build")
	gitIn(t, worker, "push", "-q", "origin", "dev-1")
	if err := (deskRemote{}).CatchUp(ctx, conductor, "dev-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(conductor, "w.txt")); err != nil {
		t.Errorf("the worktree lacks the worker's work: %v", err)
	}
	out, _ := exec.CommandContext(ctx, "git", "-C", conductor, "status", "--porcelain").Output()
	if len(out) != 0 {
		t.Errorf("the worktree is not clean: %s", out)
	}
}
