package app

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventMergedBehind is afm merging a pull request behind its base, which
// merged cleanly, without bringing it up to date first.
const EventMergedBehind = "merged_behind"

// strictChecks is a repo that can say whether a base branch's rules
// require a pull request's head to hold the branch's newest commit.
type strictChecks interface {
	StrictChecks(ctx context.Context, branch string) (bool, error)
}

// The server's GitHub reads strict checks; a change that loses it fails
// here rather than quietly updating every branch again.
var _ strictChecks = (*github.Client)(nil)

// mayLag is whether run r's open pull request p in repo may merge behind
// its base without being brought up to date: the run's update_branch is
// on_conflict, GitHub says p neither conflicts with its base nor must be
// brought up to date, and the base's rules do not require an up-to-date
// head. Where any of that cannot be read afm updates branches as always,
// and says why in the log.
func (b *backend) mayLag(ctx context.Context, r store.Run, repo string, p github.Pull) bool {
	if p.BaseRef == "" || !merge.MayLagFor(p) {
		return false
	}
	set, err := b.reviewSettings(ctx, r)
	if err != nil {
		b.cfg.Log.Warn("read the run's update_branch; afm brings branches up to date as always", "run", r.ID, "err", err)
		return false
	}
	if set.UpdateBranch != pack.UpdateOnConflict {
		return false
	}
	strict, err := b.strict(ctx, repo, p.BaseRef)
	if err != nil {
		b.cfg.Log.Warn("with update_branch on_conflict, afm could not read whether the base's rules require up-to-date branches, "+
			"so it brings branches up to date as always", "repo", repo, "base", p.BaseRef, "err", err)
		return false
	}
	return !strict
}

// lagOf is whether o's pull request may merge behind its base, and that
// base; a pull request that cannot be read may not, and the merge's own
// read says why.
func (b *backend) lagOf(ctx context.Context, o openPR, prs pullRequests) (bool, string) {
	p, err := prs.Pull(ctx, o.ticket.PR)
	if err != nil {
		return false, ""
	}
	return b.mayLag(ctx, o.run, o.repo(), p), p.BaseRef
}

// strict is whether repo's base branch's rules require an up-to-date head.
func (b *backend) strict(ctx context.Context, repo, base string) (bool, error) {
	prs, err := b.cfg.PRs(repo)
	if err != nil {
		return false, err
	}
	sc, ok := prs.(strictChecks)
	if !ok {
		return false, fmt.Errorf("the GitHub client of %s cannot read branch rules", repo)
	}
	return sc.StrictChecks(ctx, base) //nolint:wrapcheck // GitHub errors name the branch
}

// sayMergedBehind records that a pull request merged behind its base by
// res.Behind commits with no conflict, so the event log says it was not
// brought up to date first.
func (b *backend) sayMergedBehind(ctx context.Context, r store.Run, key, base string, res merge.Result) error {
	if res.Behind == 0 {
		return nil
	}
	return b.event(ctx, r.ID, EventMergedBehind, key, fmt.Sprintf("merged #%d behind %s by %d %s with no conflict, not brought up to date first",
		res.PR, base, res.Behind, plural(res.Behind, "commit", "commits")))
}
