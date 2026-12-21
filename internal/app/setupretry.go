package app

import (
	"context"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/decision"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// setupStall is the label of t's newest stall in run r when it is a setup
// stall: no builder fixes it, so afm builds it again once it is fixed.
func (b *backend) setupStall(ctx context.Context, r store.Run, t store.Ticket) (scheduler.StallLabel, bool, error) {
	evs, err := b.st.ListSubjectEvents(ctx, r.ID, t.Key, scheduler.EventStalled)
	if err != nil {
		return scheduler.StallLabel{}, false, err //nolint:wrapcheck // store errors say what failed
	}
	l, ok := scheduler.StallLabelOf(evs)
	return l, ok && l.Class == scheduler.StallSetup, nil
}

// retrySetupStalls is the sweep's retry of setup stalls: a held ticket
// whose newest stall was setup, and whose pull request's checks pass again
// on its head, is resumed by afm. One with no pull request waits for the
// operator to mark it fixed. A failure is logged and the next sweep tries
// again.
func (b *backend) retrySetupStalls(ctx context.Context) {
	if b.cfg.PRs == nil {
		return
	}
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		b.cfg.Log.Warn("list runs for setup stalls to retry", "err", err)
		return
	}
	for _, r := range runs {
		tickets, err := b.st.ListTickets(ctx, r.ID)
		if err != nil {
			b.cfg.Log.Warn("list tickets for setup stalls to retry", "run", r.ID, "err", err)
			continue
		}
		for _, t := range tickets {
			if t.State != scheduler.StateHeld || t.PR == 0 {
				continue
			}
			if err := b.retrySetup(ctx, r, t); err != nil {
				b.cfg.Log.Warn("retry a setup stall", "ticket", t.Key, "run", r.ID, "err", err)
			}
		}
	}
}

// retrySetup resumes t once its setup stall's checks pass again: only a
// ticket held now on a setup stall that was its CI staying red, with no
// wait, operator's hold, resume or open decision since.
func (b *backend) retrySetup(ctx context.Context, r store.Run, t store.Ticket) error {
	if t.Waits != "" {
		return nil
	}
	evs, err := b.st.ListSubjectEvents(ctx, r.ID, t.Key, append(slices.Clone(scheduler.HoldEventKinds), EventResumeAsked)...)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	l, ok := scheduler.HeldOnRedCISetup(evs)
	if !ok {
		return nil
	}
	open, err := b.st.OpenPersonDecisions(ctx)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	if _, held := decision.Holding(open, t.Key); held {
		return nil
	}
	prs, err := b.cfg.PRs(ticketRepo(r, t))
	if err != nil {
		return err
	}
	p, err := prs.Pull(ctx, t.PR)
	if err != nil {
		return err //nolint:wrapcheck // GitHub errors name the pull request
	}
	checks, err := prs.Checks(ctx, p.HeadSHA)
	if err != nil {
		return err //nolint:wrapcheck // GitHub errors name the commit
	}
	if !checks.Passed() {
		return nil
	}
	note := fmt.Sprintf("Its setup stall (%s) is fixed: the checks of pull request %d pass again, so afm builds it again.", l.Cause, t.PR)
	res, err := b.Resume(ctx, api.RunRef(r.ID), t.Key, api.ResumeOptions{Note: note, By: "afm", Confirm: true})
	if err != nil {
		return fmt.Errorf("resume it once its checks pass again: %w", err)
	}
	b.cfg.Log.Info("retried a setup stall once its checks passed again", "ticket", t.Key, "run", r.ID, "cause", l.Cause, "rerun", res.Rerun)
	return nil
}

// MarkSetupFixed is the operator saying the cause of key's setup stall is
// fixed: afm builds it again. A ticket whose newest stall is code, or
// that has none, is refused: fixing the setup would not unblock it.
func (b *backend) MarkSetupFixed(ctx context.Context, ref api.RunRef, key, by string) (api.ResumeResult, error) {
	r, t, _, err := b.heldTicket(ctx, ref, key)
	if err != nil {
		return api.ResumeResult{}, err
	}
	l, setup, err := b.setupStall(ctx, r, t)
	if err != nil {
		return api.ResumeResult{}, err
	}
	if !setup {
		return api.ResumeResult{}, fmt.Errorf("%s's newest stall is not a setup stall (%s): resume it with a note instead: %w",
			key, orNone(l.Class), api.ErrConflict)
	}
	note := fmt.Sprintf("%s marked its setup stall (%s) fixed, so afm builds it again.", by, l.Cause)
	// Not confirmed: a ticket that still waits on something else is
	// refused by Resume, naming the wait, rather than resumed against it.
	return b.Resume(ctx, api.RunRef(r.ID), key, api.ResumeOptions{Note: note, By: by})
}

// withStallLabel sets out's stall label from its newest stall in evs.
func withStallLabel(out *api.Ticket, evs []store.Event) {
	if l, ok := scheduler.StallLabelOf(evs); ok {
		out.StallClass, out.StallCause, out.StallFix, out.StallOwner = l.Class, l.Cause, l.Fix, l.Owner
	}
}

func orNone(s string) string {
	if s == "" {
		return "none recorded"
	}
	return s + " stall"
}
