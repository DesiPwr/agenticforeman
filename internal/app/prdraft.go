package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Events for afm moving a pull request between draft and ready for review.
const (
	EventMarkedReady = "pr_marked_ready"
	EventMadeDraft   = "pr_made_draft"
)

// markReady marks a draft ready for review once its CI passed and afm's
// review is clean, which is when GitHub asks its code owners to review it.
func (b *backend) markReady(ctx context.Context, w prWait) error {
	prs, err := b.cfg.PRs(w.o.repo())
	if err != nil {
		return err
	}
	// Read before marking, so the event can say what CI passed was made of.
	checks, err := prs.Checks(ctx, w.pull.HeadSHA)
	if err != nil {
		return err //nolint:wrapcheck // GitHub errors name the commit
	}
	evs, err := b.st.ListSubjectEvents(ctx, w.o.run.ID, w.o.ticket.Key, scheduler.CIEventKinds...)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was reading
	}
	counted, _ := b.countedChecks(evs, w.pull.HeadSHA, checks)
	if err := prs.MarkReady(ctx, w.pull.Number); err != nil {
		return err //nolint:wrapcheck // GitHub errors name the pull request
	}
	b.cfg.Log.Info("marked a pull request ready for review", "run", w.o.run.ID, "ticket", w.o.ticket.Key, "pr", w.pull.Number)
	return b.event(ctx, w.o.run.ID, EventMarkedReady, w.o.ticket.Key,
		fmt.Sprintf("marked #%d ready for review: CI passed on %s (checks counted: %s) and afm's review is clean",
			w.pull.Number, w.pull.HeadSHA, cmp.Or(strings.Join(counted, ", "), "none")))
}

// runReadier marks run's drafts ready for its scheduler the moment their CI
// passes, by the sweep's own rules (watchTicket), so a run continued after
// a restart marks them as one that never stopped does.
type runReadier struct {
	b   *backend
	run int64
}

var _ scheduler.Readier = runReadier{}

// readier is the Readier of run runID.
func (b *backend) readier(runID int64) scheduler.Readier { return runReadier{b: b, run: runID} }

func (r runReadier) MarkReady(ctx context.Context, key string) error {
	run, err := r.b.st.GetRun(ctx, r.run)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was reading
	}
	t, err := r.b.st.GetTicket(ctx, r.run, key)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	_, _, err = r.b.watchTicket(ctx, run, t, true)
	return err
}

// readyToMerge marks a draft ready for review that a person asked to merge
// and whose only wait is being a draft, as the sweep would mark it.
func (b *backend) readyToMerge(ctx context.Context, o openPR, p github.Pull) error {
	if err := b.markReady(ctx, prWait{o: o, pull: p}); err != nil {
		return fmt.Errorf("%w: %s's pull request #%d is a draft and afm could not mark it ready: %w", api.ErrConflict, o.ticket.Key, p.Number, err)
	}
	return nil
}

// draftUnsettled converts to drafts the open pull requests of running runs
// whose CI is not green on their head, as one afm opened before it opened
// drafts, so no one is asked to approve them until the sweep marks them
// ready. A repo without drafts is told of in the inbox, once, and skipped.
func (b *backend) draftUnsettled(ctx context.Context) error {
	runs, err := b.st.ListRuns(ctx, store.RunRunning)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	noDrafts := map[string]bool{}
	var errs []error
	for _, r := range runs {
		if err := b.draftRun(ctx, r, noDrafts); err != nil {
			errs = append(errs, fmt.Errorf("run %d: %w", r.ID, err))
		}
	}
	return errors.Join(errs...)
}

// draftRun is draftUnsettled for one run's tickets in review; noDrafts are
// the repos found without drafts, told of already.
func (b *backend) draftRun(ctx context.Context, r store.Run, noDrafts map[string]bool) error {
	tickets, err := b.st.ListTickets(ctx, r.ID)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	var errs []error
	for _, t := range tickets {
		o := openPR{run: r, ticket: t}
		if t.State != scheduler.StateReview || t.PR == 0 || noDrafts[o.repo()] {
			continue
		}
		err := b.draftIfUnsettled(ctx, o)
		switch {
		case errors.Is(err, github.ErrNoDrafts):
			noDrafts[o.repo()] = true
			warnOperator(b.st, r.ID, o.repo(), b.cfg.Log)(ctx, t.Key, ship.NoDraftsWarning)
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", t.Key, err))
		}
	}
	return errors.Join(errs...)
}

// draftIfUnsettled converts the ticket's pull request to a draft when it
// is open, ready for review and its CI has not passed on its head.
func (b *backend) draftIfUnsettled(ctx context.Context, o openPR) error {
	prs, err := b.cfg.PRs(o.repo())
	if err != nil {
		return err
	}
	p, err := prs.Pull(ctx, o.ticket.PR)
	if err != nil || p.State != github.Open || p.Draft {
		return err //nolint:wrapcheck // GitHub errors name the pull request
	}
	c, err := prs.Checks(ctx, p.HeadSHA)
	if err != nil || c.Passed() {
		return err //nolint:wrapcheck // as above
	}
	if err := prs.MarkDraft(ctx, p.Number); err != nil {
		return err //nolint:wrapcheck // as above
	}
	b.cfg.Log.Info("made a pull request a draft until its CI is green", "run", o.run.ID, "ticket", o.ticket.Key, "pr", p.Number)
	return b.event(ctx, o.run.ID, EventMadeDraft, o.ticket.Key,
		fmt.Sprintf("made #%d a draft on server start: its CI has not passed on %s", p.Number, p.HeadSHA))
}
