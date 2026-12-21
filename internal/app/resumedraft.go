package app

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// draftStuckAfter is how long afm may leave a ticket's draft pull request
// unmoved before afm resume takes the ticket as stuck.
const draftStuckAfter = time.Hour

// stuckDraft reports whether t is in review with a draft pull request
// GitHub still has open and afm has not moved for over draftStuckAfter,
// as one whose builder was refused can be: nothing will move it, so afm
// resume takes it. next says what afm does with it then.
func (b *backend) stuckDraft(ctx context.Context, r store.Run, t store.Ticket) (string, bool) {
	if t.State != scheduler.StateReview || t.PR == 0 {
		return "", false
	}
	since := b.now().Sub(t.UpdatedAt)
	if since < draftStuckAfter {
		return "", false
	}
	repo := cmp.Or(t.Repo, r.Repo)
	prs, err := b.cfg.PRs(repo)
	if err != nil {
		b.cfg.Log.Warn("open GitHub to check a resumed pull request", "repo", repo, "pr", t.PR, "err", err)
		return "", false
	}
	p, err := prs.Pull(ctx, t.PR)
	if err != nil {
		b.cfg.Log.Warn("read a resumed pull request", "repo", repo, "pr", t.PR, "err", err)
		return "", false
	}
	if p.State != github.Open || !p.Draft {
		return "", false
	}
	return fmt.Sprintf("its draft pull request %d has not moved for %s, so afm builds it again on its branch %s, "+
		"toward that pull request", t.PR, since.Round(time.Minute), t.Branch), true
}
