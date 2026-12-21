package scheduler

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Rerouter builds a ticket a run took out, as it belongs in another repo,
// on that repo: in a run of the kept project holding it, or,
// with none, left in the tracker's ready state for Home to name. It says
// what it did. The server is one.
type Rerouter interface {
	Reroute(ctx context.Context, key, repo string) (string, error)
}

// otherRepo is the repo t's Repo: line names when the run holds it not:
// such a ticket cannot be built here (a web ticket in an API run).
// A run that does not know its repos finds none.
func (s *Scheduler) otherRepo(t tracker.Ticket) (string, bool) {
	return s.notHeld(plan.NamedRepo(t.Description))
}

// notHeld is named when it is a repo the run does not hold. None named,
// or a run that does not know its repos, finds none.
func (s *Scheduler) notHeld(named string) (string, bool) {
	if named == "" || len(s.cfg.Repos) == 0 || plan.HoldsRepo(named, s.cfg.Repos) {
		return "", false
	}
	return named, true
}

// otherRepoWhy says why a ticket for repo does not join a run holding
// repos: it needs a repo the run does not hold, so it stays in the
// tracker's ready state for a run on that repo.
func otherRepoWhy(repo string, repos []string, state string) string {
	return fmt.Sprintf("it needs repo %s, which this run does not hold (it holds %s); it stays in %s for a run on %s",
		repo, strings.Join(repos, ", "), state, repo)
}

// reroute takes a stalled ticket whose work belongs in repo out of the
// run, back to the tracker's ready state, and has the rerouter build it
// there, asking no person. Its work stays on its branch.
func (s *Scheduler) reroute(ctx context.Context, l *loop, st *stalled, repo, why string) {
	ctx = context.WithoutCancel(ctx)
	key := st.t.Key
	b := st.body()
	b.Decision = why
	s.stallEvent(ctx, key, EventStallRerouted, b)
	waits := fmt.Sprintf("belongs in %s, which this run does not hold: %s", repo, why)
	s.drop(ctx, l, store.Ticket{Key: key, Branch: st.sb.Branch, PR: st.pr, Attempts: st.attempt}, waits, DropAsked{By: "afm", Reason: waits})
	done := fmt.Sprintf("afm moved it back to %s for a plan on %s", s.cfg.Query.State, repo)
	if s.d.Rerouter != nil {
		got, err := s.d.Rerouter.Reroute(ctx, key, repo)
		switch {
		case err != nil:
			done += fmt.Sprintf("; planning it there failed: %v", err)
			s.log.Warn("plan a rerouted ticket on its repo", "ticket", key, "repo", repo, "err", err)
		default:
			done = got
		}
	}
	s.comment(ctx, key, fmt.Sprintf("afm took this ticket out of run %d: it %s.\n\n%s. Work is kept: %s.", s.cfg.RunID, waits, done, st.kept))
	s.log.Info("rerouted to its repo", "ticket", key, "repo", repo)
}
