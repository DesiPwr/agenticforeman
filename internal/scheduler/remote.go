package scheduler

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Remote hands a ticket to a worker machine to build: the worker
// builds it on the ticket's branch and pushes its work, and the conductor
// then runs the checks and the review and opens the pull request, so a
// worker never opens one. Build returns once the worker says how it went;
// an error wrapping ErrTakenBack is a ticket the conductor took back from
// it, as it went offline, said it was going away or was paused. CatchUp
// brings the conductor's worktree up to what the worker pushed.
type Remote interface {
	Build(ctx context.Context, b RemoteBuild) (RemoteResult, error)
	CatchUp(ctx context.Context, dir, branch string) error
}

// RemoteBuild is one ticket for one worker: the machine, the run, the
// ticket, its repo, base and branch, and the builder's brief.
type RemoteBuild struct {
	Machine  string
	Run      int64
	Key      string
	Title    string
	Criteria string
	Repo     string
	Base     string
	Branch   string
	Brief    string
}

// RemoteResult is how a worker's build went: done with the commit it
// pushed, or not, saying why.
type RemoteResult struct {
	Done bool
	Head string
	Why  string
}

// Health hears how each ticket's build went on each machine, so a worker
// whose builds fail where the same tickets pass elsewhere is paused
type Health interface {
	BuildFailed(ctx context.Context, machine, ticket string) error
	BuildPassed(ctx context.Context, machine, ticket string) error
}

// buildRemotely hands the job's ticket to its placed worker, and on to
// another when one takes it back, until a worker builds it or the
// conductor must: true is the ticket built on a worker, whose work the
// worktree now holds; false is for the conductor to build, from whatever
// the workers pushed.
func (j *job) buildRemotely(ctx context.Context) (bool, string, error) {
	s := j.s
	for j.machine != Conductor && s.d.Remote != nil {
		res, err := s.d.Remote.Build(ctx, j.remoteBuild())
		if cerr := s.d.Remote.CatchUp(ctx, j.sb.Dir, j.sb.Branch); cerr != nil {
			s.log.Warn("bring the worktree up to the work its worker pushed", "ticket", j.t.Key, "machine", j.machine, "err", cerr)
		}
		switch {
		case ctx.Err() != nil:
			return false, "", fmt.Errorf("hand %s to %s: %w", j.t.Key, j.machine, ctx.Err())
		case err == nil && res.Done:
			return true, res.Why, nil
		case errors.Is(err, ErrHeldForPerson):
			// No builder can fix it, here or elsewhere.
			return false, "", asHold(HoldPerson, err)
		case errors.Is(err, ErrTakenBack):
			next := s.placeAgain(ctx, j.t)
			s.recordMove(ctx, j.t.Key, j.machine, next, err.Error())
			j.machine = next
		default:
			why := res.Why
			if err != nil {
				why = err.Error()
			}
			s.healthFailed(ctx, j.machine, j.t.Key)
			s.recordMove(ctx, j.t.Key, j.machine, Conductor, "its build failed there: "+why)
			j.machine = Conductor
		}
	}
	return false, "", nil
}

func (j *job) remoteBuild() RemoteBuild {
	return RemoteBuild{
		Machine: j.machine, Run: j.s.cfg.RunID, Key: j.t.Key, Title: j.t.Title, Criteria: tracker.Criteria(j.t.Description),
		Repo: j.s.repoOf(j.t.Key), Base: j.lane().Base, Branch: j.sb.Branch, Brief: j.t.Description,
	}
}

// placeAgain places a ticket taken back from its worker: another worker
// with capacity, or the conductor.
func (s *Scheduler) placeAgain(ctx context.Context, t tracker.Ticket) string {
	if s.pinnedToConductor(ctx, t.Key) {
		return Conductor
	}
	p, err := s.placement().Place(ctx, t)
	if err != nil || p.Machine == "" || s.d.Remote == nil {
		return Conductor
	}
	return p.Machine
}

// recordMove records that a ticket left machine from for to, and why.
func (s *Scheduler) recordMove(ctx context.Context, key, from, to, why string) {
	s.log.Warn("a ticket moves to another machine", "ticket", key, "from", from, "to", to, "why", why)
	s.recordEvent(ctx, key, EventMoved, MovedBody{From: from, To: to, Why: why})
}

func (s *Scheduler) healthFailed(ctx context.Context, machine, key string) {
	if s.d.Health == nil {
		return
	}
	if err := s.d.Health.BuildFailed(ctx, machine, key); err != nil {
		s.log.Warn("record a failed build on a machine", "ticket", key, "machine", machine, "err", err)
	}
}

// healthPassed tells the watch a ticket's build passed on machine.
func (s *Scheduler) healthPassed(ctx context.Context, machine, key string) {
	if s.d.Health == nil {
		return
	}
	if err := s.d.Health.BuildPassed(ctx, machine, key); err != nil {
		s.log.Warn(fmt.Sprintf("record a passed build on %s", machine), "ticket", key, "err", err)
	}
}
