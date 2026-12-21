package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// blockerPRs read a run's tickets' blockers built in other repos from
// their pull requests on GitHub. A blocker is found by its
// newest attempt in any run, as a producer in another repo is built by a
// run of its own.
type blockerPRs struct {
	st    *store.Store
	runID int64
	gh    *github.Pool
}

// BlockerPR is blocker's pull request as GitHub has it, or an error
// wrapping store.ErrNotFound when it has none in a repo other than
// ticket's.
func (b blockerPRs) BlockerPR(ctx context.Context, ticket, blocker string) (scheduler.BlockerPR, error) {
	own, err := b.st.GetTicket(ctx, b.runID, ticket)
	if err != nil {
		return scheduler.BlockerPR{}, fmt.Errorf("read %s's repo: %w", ticket, err)
	}
	t, err := b.st.LatestTicket(ctx, blocker)
	if err != nil {
		return scheduler.BlockerPR{}, err //nolint:wrapcheck // it names the ticket and wraps ErrNotFound
	}
	if t.PR == 0 || t.Repo == "" || strings.EqualFold(t.Repo, own.Repo) {
		return scheduler.BlockerPR{}, fmt.Errorf("%s has no pull request in a repo other than %s's: %w", blocker, ticket, store.ErrNotFound)
	}
	c, err := b.gh.Client(t.Repo)
	if err != nil {
		return scheduler.BlockerPR{}, fmt.Errorf("read %s's pull request: %w", blocker, err)
	}
	s, err := c.State(ctx, t.PR)
	if err != nil {
		return scheduler.BlockerPR{}, fmt.Errorf("read %s's pull request in %s: %w", blocker, t.Repo, err)
	}
	return scheduler.BlockerPR{Key: blocker, Repo: t.Repo, PR: t.PR, State: string(s.State), MergeCommit: s.MergeCommit, URL: s.URL}, nil
}
