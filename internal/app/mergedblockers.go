package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// mergedBlockers find a blocker's pull request merged on GitHub when the
// tracker still has it not done, as one merged by hand or built by another
// server's afm. A pull request counts only when it is merged, its
// head branch carries the blocker's key (as afm names branches; a title
// never counts) and it merged into the base of the repo the blocker is in.
type mergedBlockers struct {
	st *store.Store
	tr ticketGetter
	// main is the run's own repo, owner/name, and bases each of the run's
	// repos' base branch.
	main  string
	bases map[string]string
	open  func(repo string) (mergeFinder, error)
}

// MergedBlocker is blocker's merged pull request, if GitHub has one, for a
// ticket waiting on it in repo (empty for the run's own).
func (m mergedBlockers) MergedBlocker(ctx context.Context, repo, blocker string) (scheduler.BlockerPR, bool, error) {
	in, ok, err := m.blockerRepo(ctx, cmp.Or(repo, m.main), blocker)
	if err != nil || !ok {
		return scheduler.BlockerPR{}, false, err
	}
	f, err := m.open(in)
	if err != nil {
		return scheduler.BlockerPR{}, false, fmt.Errorf("open GitHub for %s: %w", in, err)
	}
	prs, err := f.FindMerged(ctx, "", blocker)
	if err != nil {
		return scheduler.BlockerPR{}, false, fmt.Errorf("look for %s's pull request in %s: %w", blocker, in, err)
	}
	back, err := sentBackAt(ctx, m.st, blocker)
	if err != nil {
		return scheduler.BlockerPR{}, false, err
	}
	base := m.baseOf(in)
	for _, pr := range prs {
		// A closed pull request never merged has no merge commit.
		if pr.MergeCommit == "" || !names(pr.Head, blocker) || (base != "" && pr.Base != base) {
			continue
		}
		if !back.IsZero() && !pr.MergedAt.After(back) {
			continue
		}
		return scheduler.BlockerPR{Key: blocker, Repo: in, PR: pr.Number, State: string(github.Merged), MergeCommit: pr.MergeCommit, URL: pr.URL}, true, nil
	}
	return scheduler.BlockerPR{}, false, nil
}

// blockerRepo is the repo blocker is built in, as the run holds it: the
// one a run of this server built it in, else its description's Repo: line,
// else own, the waiting ticket's. A blocker in a repo the run does not
// hold is not looked for: only its tracker status counts.
func (m mergedBlockers) blockerRepo(ctx context.Context, own, blocker string) (string, bool, error) {
	named, err := m.namedRepo(ctx, blocker)
	if err != nil || named == "" {
		return own, err == nil, err
	}
	repos := make([]string, 0, len(m.bases))
	for r := range m.bases {
		repos = append(repos, r)
	}
	if !plan.HoldsRepo(named, repos) {
		return "", false, nil
	}
	r, _, err := plan.TicketRepo(blocker, named, "", repos)
	return r, err == nil && r != "", err //nolint:wrapcheck // it names the ticket and the repo
}

// namedRepo is the repo afm's store or the tracker names for blocker, or "".
func (m mergedBlockers) namedRepo(ctx context.Context, blocker string) (string, error) {
	t, err := m.st.LatestTicket(ctx, blocker)
	switch {
	case err == nil && t.Repo != "":
		return t.Repo, nil
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return "", fmt.Errorf("read %s from afm's runs: %w", blocker, err)
	}
	got, err := m.tr.Get(ctx, blocker)
	if err != nil {
		return "", fmt.Errorf("read %s from the tracker: %w", blocker, err)
	}
	return plan.NamedRepo(got.Description), nil
}

// baseOf is repo's base branch, matched in any case, or "" when the run
// does not say, which takes a merge into any branch.
func (m mergedBlockers) baseOf(repo string) string {
	for r, base := range m.bases {
		if strings.EqualFold(r, repo) {
			return base
		}
	}
	return ""
}
