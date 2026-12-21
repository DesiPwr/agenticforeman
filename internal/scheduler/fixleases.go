package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The fix rounds on an open pull request, as a waiting one's ticket names
// it ("CI fix waits: DEV-2 holds api"), and any other push.
const (
	fixCI      = "CI fix"
	fixReview  = "Review fix"
	anyPublish = "Publish"
)

// grantFunc grants a ticket leases on the named surfaces, or says which
// another ticket holds.
type grantFunc func(ctx context.Context, runID int64, ticket string, names []string, beside store.Beside) ([]store.Lease, error)

// leasePush leases, before a push, the surfaces it changes files in that
// its ticket may need a lease on. A fix round first takes those its ticket
// produces: it started with none. Then every push takes those of
// its repo the ticket was never granted, outside its plan too: a
// file a format check reformats is in a free surface far more often than a
// held one, and the push check would refuse it and stall the ticket for a
// person. A push changing only the pull request's description, or files
// outside every surface, takes none and never waits. While another ticket
// holds one it waits, saying so on the ticket once, until it is free or afm
// stops.
func (j *job) leasePush(ctx context.Context) error {
	s := j.s
	pushes := j.lane().Pushes
	if pushes == nil || s.d.Surfaces == nil {
		return nil
	}
	if j.fixRound != "" {
		names, err := pushes.PushSurfaces(ctx, j.t.Key, j.sb.Dir, j.sb.Branch)
		if err != nil {
			return fmt.Errorf("read the surfaces the %s round's push touches: %w", j.fixRound, err)
		}
		if err := j.leaseUntilFree(ctx, names, s.d.Surfaces.GrantProducedLeasesOn); err != nil {
			return err
		}
	}
	names, err := pushes.UnleasedSurfaces(ctx, j.t.Key, j.sb.Dir, j.sb.Branch)
	if err != nil {
		return fmt.Errorf("read the surfaces the push touches with no lease: %w", err)
	}
	return j.leaseUntilFree(ctx, names, s.d.Surfaces.GrantPushLeases)
}

// leaseUntilFree grants the ticket names, waiting while another ticket
// holds one.
func (j *job) leaseUntilFree(ctx context.Context, names []string, grant grantFunc) error {
	s := j.s
	if len(names) == 0 {
		return nil
	}
	what := cmp.Or(j.fixRound, anyPublish)
	said := ""
	for {
		granted, err := grant(ctx, s.cfg.RunID, j.t.Key, names, s.beside(j.t.Key))
		var held *store.LeaseHeldError
		switch {
		case err == nil:
			s.logGranted(j.t.Key, granted)
			if said != "" {
				j.sayPushWaits(ctx, "")
			}
			return nil
		case !errors.As(err, &held):
			return fmt.Errorf("lease the surfaces the %s push touches: %w", what, err)
		}
		if why := fmt.Sprintf("%s waits: %s holds %s", what, held.Holder, held.Surface); why != said {
			said = why
			s.log.Info("push waits for a surface it touches", "ticket", j.t.Key, "holder", held.Holder, "surface", held.Surface)
			j.sayPushWaits(ctx, why)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s waits for %s, which %s holds: %w", what, held.Surface, held.Holder, ctx.Err())
		case <-time.After(s.cfg.PollInterval):
		}
	}
}

// sayPushWaits records on the ticket why its push waits, empty once it no
// longer does, for the inbox and status.
func (j *job) sayPushWaits(ctx context.Context, why string) {
	if err := j.s.d.Store.SetTicketWaits(context.WithoutCancel(ctx), j.s.cfg.RunID, j.t.Key, why); err != nil {
		j.s.log.Warn("record why a push waits", "ticket", j.t.Key, "err", err)
	}
}
