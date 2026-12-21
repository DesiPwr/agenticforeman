package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// prKinds are the events that name a ticket's pull request once it opened.
var prKinds = slices.Concat(scheduler.StallEventKinds, scheduler.ChangesEventKinds, scheduler.CIEventKinds,
	[]string{scheduler.EventContinued})

// recoverPR gives a held or stalled ticket whose row names no pull request
// the one its run's events last name, when GitHub still has it open, and
// saves it on the row so the run finds it too. An older afm could hold a
// ticket with a save that named none, which dropped it.
func (b *backend) recoverPR(ctx context.Context, r store.Run, t store.Ticket) (store.Ticket, error) {
	if (t.State != scheduler.StateHeld && t.State != scheduler.StateStalled) || t.PR != 0 {
		return t, nil
	}
	evs, err := b.st.ListSubjectEvents(ctx, r.ID, t.Key, prKinds...)
	if err != nil {
		return t, err //nolint:wrapcheck // store errors say what failed
	}
	pr, branch := 0, ""
	for _, e := range evs {
		var named struct {
			PR     int    `json:"pr"`
			Branch string `json:"branch"`
		}
		if json.Unmarshal([]byte(e.Body), &named) == nil && named.PR != 0 {
			pr, branch = named.PR, cmp.Or(named.Branch, branch)
		}
	}
	if pr == 0 || !b.prStillOpen(ctx, r.Repo, pr) {
		return t, nil
	}
	t.PR, t.Branch = pr, cmp.Or(t.Branch, branch)
	if err := b.st.SaveTicket(ctx, t); err != nil {
		return t, fmt.Errorf("keep %s's pull request %d: %w", t.Key, pr, err)
	}
	b.cfg.Log.Info("found the pull request a held ticket's row lost", "ticket", t.Key, "run", r.ID, "pr", pr)
	return t, nil
}

// prStillOpen reports whether GitHub has the pull request open. One GitHub
// cannot say about is taken as not open, so nothing is sent to it.
func (b *backend) prStillOpen(ctx context.Context, repo string, pr int) bool {
	prs, err := b.cfg.PRs(repo)
	if err != nil {
		b.cfg.Log.Warn("open GitHub to check a pull request", "repo", repo, "pr", pr, "err", err)
		return false
	}
	p, err := prs.Pull(ctx, pr)
	if err != nil {
		b.cfg.Log.Warn("read a pull request", "repo", repo, "pr", pr, "err", err)
		return false
	}
	return p.State == github.Open
}
