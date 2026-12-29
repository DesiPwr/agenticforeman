package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// prStater reads a pull request's state. *github.Client is one.
type prStater interface {
	State(ctx context.Context, number int) (github.Status, error)
}

// resumeMergeWaits resumes each held ticket an answered decision holds
// until another ticket merges, once that one has merged, by afm or outside
// it: back in the queue from its recovery ref with the decision as its
// note, as afm resume does, with no person step. One whose awaited ticket
// was closed without merging stays held, its wait saying so. Otherwise
// nothing acts on the merge until an operator resumes it by hand.
func (b *backend) resumeMergeWaits(ctx context.Context) error {
	b.resuming.Lock()
	defer b.resuming.Unlock()
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	m := &merges{b: b, finders: map[string]mergeFinder{}}
	var errs []error
	for _, r := range runs {
		tickets, err := b.st.ListTickets(ctx, r.ID)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		for _, t := range tickets {
			if !scheduler.WaitsForDecisionMerge(t) {
				continue
			}
			if err := m.followWait(ctx, r, t); err != nil {
				errs = append(errs, fmt.Errorf("%s in run %d: %w", t.Key, r.ID, err))
			}
		}
	}
	return errors.Join(errs...)
}

// followWait resumes t, held in run r for another ticket's merge, once it
// merged, or records that it closed without merging. A ticket a later run
// took up is that run's to follow.
func (m *merges) followWait(ctx context.Context, r store.Run, t store.Ticket) error {
	w, _ := scheduler.DecisionMergeWait(t.Waits)
	latest, err := m.b.st.LatestTicket(ctx, t.Key)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	if latest.RunID != r.ID {
		return nil
	}
	d, err := m.b.st.PersonDecisionByID(ctx, w.Decision)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	merged, closed, err := m.waitedFor(ctx, ticketRepo(r, t), w.After, d.CreatedAt)
	switch {
	case err != nil:
		return err
	case merged != "":
		return m.b.resumeWaited(ctx, r, t, d, w.After, merged)
	case closed != "":
		m.b.cfg.Log.Info("the ticket a held ticket waits for closed without merging; it stays held", "ticket", t.Key, "after", w.After, "decision", d.ID)
		return m.b.st.SetTicketWaits(ctx, r.ID, t.Key, scheduler.ClosedMergeWaits(w.After, d.ID, closed)) //nolint:wrapcheck // as above
	}
	return nil
}

// waitedFor reads whether the ticket after merged since: merged says how
// ("pull request #1871"), closed says how it closed without merging, and
// both are empty while it may still merge. afm's own record of a merge is
// read first; GitHub's, in repo or the ticket's own, covers a merge outside
// afm.
func (m *merges) waitedFor(ctx context.Context, repo, after string, since time.Time) (merged, closed string, err error) {
	other, err := m.b.st.LatestTicket(ctx, after)
	known := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", "", err //nolint:wrapcheck // store errors say what failed
	}
	if known && other.State == scheduler.StateDone {
		return cmp.Or(prName(other.PR), "by afm in run "+fmt.Sprint(other.RunID)), "", nil
	}
	if known {
		repo = cmp.Or(other.Repo, repo)
	}
	f, err := m.finder(repo)
	if err != nil {
		return "", "", err
	}
	if since, err = countsFrom(ctx, m.b.st, after, since); err != nil {
		return "", "", err
	}
	prs, err := f.FindMerged(ctx, "", after)
	if err != nil {
		return "", "", err //nolint:wrapcheck // github errors name the search
	}
	if pr, ok := firstAfter(prs, since, func(pr github.MergedPull) bool {
		return (known && other.PR != 0 && pr.Number == other.PR) || names(pr.Title, after) || names(pr.Head, after)
	}); ok {
		return prName(pr.Number), "", nil
	}
	if !known {
		return "", "", nil
	}
	return m.closedWithoutMerge(ctx, f, other)
}

// closedWithoutMerge says how the ticket other closed without merging, ""
// while it may still merge.
func (m *merges) closedWithoutMerge(ctx context.Context, f mergeFinder, other store.Ticket) (string, string, error) {
	if other.State == scheduler.StateClosed || other.State == scheduler.StateDropped {
		return "", fmt.Sprintf("%s was %s in run %d without merging", other.Key, other.State, other.RunID), nil
	}
	st, ok := f.(prStater)
	if other.PR == 0 || !ok {
		return "", "", nil
	}
	s, err := st.State(ctx, other.PR)
	if err != nil {
		return "", "", err //nolint:wrapcheck // github errors name the pull request
	}
	if s.State != github.Closed {
		return "", "", nil
	}
	return "", fmt.Sprintf("%s's pull request #%d was closed without merging", other.Key, other.PR), nil
}

func prName(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("pull request #%d", n)
}

// resumeWaited resumes t as afm resume does, confirmed, with the decision
// that held it as its builder's note, from the recovery ref its hold kept.
func (b *backend) resumeWaited(ctx context.Context, r store.Run, t store.Ticket, d store.PersonDecision, after, merged string) error {
	res, err := b.Resume(ctx, api.RunRef(r.ID), t.Key, api.ResumeOptions{Note: scheduler.MergedWaitNote(d, after, merged),
		By: cmp.Or(d.AnsweredBy, "afm"), Confirm: true})
	if err != nil {
		return fmt.Errorf("resume it once %s merged: %w", after, err)
	}
	b.cfg.Log.Info("resumed a held ticket once the ticket it waited for merged", "ticket", t.Key, "after", after, "merged", merged,
		"decision", d.ID, "run", r.ID, "rerun", res.Rerun)
	return nil
}
