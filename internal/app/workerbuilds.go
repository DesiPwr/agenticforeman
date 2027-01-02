package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// workerBuilds is the server's side of building tickets on worker
// machines: its desk of worker builds, which machines may take
// a ticket, the versions a worker must run, and the watch that hears how
// builds went.
type workerBuilds struct {
	desk     *conductor.Desk
	placer   fleet.Placer
	machines *store.Store
	versions link.Versions
	health   scheduler.Health
}

// workerSide is a run's readier that can hand its tickets to workers: the
// server's runReadier while serve has worker machines.
type workerSide interface {
	workerSide(runRepo string, ticketRepos map[string]string, builders map[string]workerproto.BuilderSpec,
		next scheduler.Placement) (scheduler.Placement, scheduler.Remote, scheduler.Health)
}

// workerSideOf sets deps' remote builds and health from the run's readier
// when it can hand tickets to workers, and keeps the run's placement
// to workers that may take each ticket now, on the conductor's
// versions; otherwise every ticket builds on the conductor, as before
// workers.
func workerSideOf(deps *scheduler.Deps, ready func(int64) scheduler.Readier, runID int64, runRepo string, ticketRepos map[string]string,
	builders map[string]workerproto.BuilderSpec) {
	ws, ok := readierOf(ready, runID).(workerSide)
	if !ok {
		return
	}
	place, remote, health := ws.workerSide(runRepo, ticketRepos, builders, deps.Placement)
	if remote == nil {
		return
	}
	deps.Placement, deps.Remote, deps.Health = place, remote, health
}

func (r runReadier) workerSide(runRepo string, ticketRepos map[string]string, builders map[string]workerproto.BuilderSpec,
	next scheduler.Placement) (scheduler.Placement, scheduler.Remote, scheduler.Health) {
	wb := r.b.builds
	if wb == nil {
		return nil, nil, nil
	}
	if next == nil {
		next = scheduler.ConductorOnly{}
	}
	repoOf := func(key string) string { return cmp.Or(ticketRepos[key], runRepo) }
	place := link.OnVersions{
		Next:     fleetPlacement{next: next, placer: wb.placer, repoOf: repoOf},
		Machines: wb.machines,
		Versions: func() link.Versions { return wb.versions },
	}
	return place, deskRemote{desk: wb.desk, runRepo: runRepo, builders: builders}, wb.health
}

// fleetPlacement keeps next's choice of a worker only while that worker
// may take the ticket now: online, allowed the ticket's own repo, with a
// slot its live leases leave free. Otherwise the conductor builds it.
type fleetPlacement struct {
	next   scheduler.Placement
	placer fleet.Placer
	repoOf func(key string) string
}

func (p fleetPlacement) Place(ctx context.Context, t tracker.Ticket) (scheduler.Place, error) {
	pl, err := p.next.Place(ctx, t)
	return p.keep(ctx, t, pl, err)
}

// PlaceIn is Place weighing the run's room, when next weighs one: without
// it a busy conductor looked free and kept every ticket.
func (p fleetPlacement) PlaceIn(ctx context.Context, t tracker.Ticket, room scheduler.Room) (scheduler.Place, error) {
	rp, ok := p.next.(scheduler.RoomPlacement)
	if !ok {
		return p.Place(ctx, t)
	}
	pl, err := rp.PlaceIn(ctx, t, room)
	return p.keep(ctx, t, pl, err)
}

// MayTake says why machine may not take t now, a ticket pinned to it:
// a worker the fleet does not allow it, by the same check that
// keeps a placement, else whatever next says; "" when it may.
func (p fleetPlacement) MayTake(ctx context.Context, t tracker.Ticket, room scheduler.Room, machine string) (string, error) {
	if machine != scheduler.Conductor {
		if ok, why := p.placer.Allows(ctx, machine, p.repoOf(t.Key)); !ok {
			return why, nil
		}
	}
	pp, ok := p.next.(scheduler.PinnedPlacement)
	if !ok {
		return "", nil
	}
	return pp.MayTake(ctx, t, room, machine) //nolint:wrapcheck // the placement's own answer
}

// keep keeps next's choice pl of a worker only while that worker may take
// the ticket now.
func (p fleetPlacement) keep(ctx context.Context, t tracker.Ticket, pl scheduler.Place, err error) (scheduler.Place, error) {
	if err != nil || pl.Machine == scheduler.Conductor || pl.Machine == "" {
		return pl, err //nolint:wrapcheck // the placement's own answer
	}
	if ok, why := p.placer.Allows(ctx, pl.Machine, p.repoOf(t.Key)); !ok {
		return scheduler.Place{Machine: scheduler.Conductor, Why: fmt.Sprintf("the conductor builds it: %s was chosen, but %s", pl.Machine, why)}, nil
	}
	return pl, nil
}

// deskRemote hands a ticket to its worker through the server's one desk,
// the one a worker asks over the link, and brings the
// conductor's worktree up to what the worker pushed.
type deskRemote struct {
	desk    *conductor.Desk
	runRepo string
	// builders are each repo's builder commands, by owner/name in lower
	// case.
	builders map[string]workerproto.BuilderSpec
}

// grant is the work grant for b, with its repo's builder commands.
func (d deskRemote) grant(b scheduler.RemoteBuild) workerproto.WorkGrant {
	g := grantOf(b, d.runRepo)
	g.Builder = d.builders[strings.ToLower(g.Plan.Repo)]
	return g
}

func (d deskRemote) Build(ctx context.Context, b scheduler.RemoteBuild) (scheduler.RemoteResult, error) {
	res, err := d.desk.Hand(ctx, b.Machine, d.grant(b))
	switch {
	case errors.Is(err, conductor.ErrLeaseRevoked):
		return scheduler.RemoteResult{}, fmt.Errorf("%w: %w", scheduler.ErrTakenBack, err)
	case err != nil:
		return scheduler.RemoteResult{}, err //nolint:wrapcheck // the desk names the ticket and machine
	case res.Outcome == workerproto.OutcomeHeld:
		return scheduler.RemoteResult{Why: res.Why}, fmt.Errorf("%w: %s on %s: %s", scheduler.ErrHeldForPerson, b.Key, b.Machine, res.Why)
	}
	return scheduler.RemoteResult{Done: res.Outcome == workerproto.OutcomeDone, Head: res.Head, Why: res.Why}, nil
}

// grantOf is the work grant for b: its base without the remote's name, as
// the worker fetches from its own clone's origin.
func grantOf(b scheduler.RemoteBuild, runRepo string) workerproto.WorkGrant {
	base := b.Base
	if _, after, ok := strings.Cut(base, "/"); ok {
		base = after
	}
	var criteria []string
	for _, line := range strings.Split(b.Criteria, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			criteria = append(criteria, line)
		}
	}
	return workerproto.WorkGrant{
		Run:    b.Run,
		Ticket: workerproto.Ticket{Key: b.Key, Title: b.Title, Criteria: criteria},
		Brief:  b.Brief,
		Plan:   workerproto.PlanPart{Repo: cmp.Or(b.Repo, runRepo), Base: base, Branch: b.Branch},
	}
}

// CatchUp fast-forwards the worktree in dir to the branch as the worker
// pushed it; a branch the worker never pushed leaves the worktree as it is.
func (deskRemote) CatchUp(ctx context.Context, dir, branch string) error {
	if err := gitOut(ctx, dir, "fetch", "--quiet", "origin", "+refs/heads/"+branch+":refs/remotes/origin/"+branch); err != nil {
		return err
	}
	return gitOut(ctx, dir, "merge", "--quiet", "--ff-only", "origin/"+branch)
}
