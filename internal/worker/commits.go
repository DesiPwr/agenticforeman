package worker

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/commitcheck"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// commitRounds is how many times commits refused for their subjects go back
// to the builder before the work fails, as on the conductor.
const commitRounds = 2

// holdCommits holds the branch's new commits to the repo's commit template
// before a push, as the conductor's push check does: a commit
// out of shape is undone and the builder commits its work again in shape.
// gated says the review gate has passed the work, so the rewrite must
// leave its files as they are.
func (j *job) holdCommits(ctx context.Context, gated bool) error {
	if j.g.CommitTemplate == "" {
		return nil
	}
	c := commitcheck.New("origin/"+j.g.Plan.Base, "origin", naming.Shapes{Commit: j.g.CommitTemplate})
	for round := 1; ; round++ {
		err := c.Check(ctx, j.g.Ticket.Key, j.dir, j.g.Plan.Branch)
		var refused *commitcheck.Refused
		if !errors.As(err, &refused) {
			return err //nolint:wrapcheck // commitcheck names the branch
		}
		if round > commitRounds || j.session == "" {
			return fmt.Errorf("the builder's commits are not in the repo's shape: %w", refused)
		}
		if err := j.rewriteCommits(ctx, c, refused, round, gated); err != nil {
			return err
		}
	}
}

// rewriteCommits has the builder commit its work again with subjects in
// the template's shape. afm undoes the commits, since builders may not
// reset.
func (j *job) rewriteCommits(ctx context.Context, c *commitcheck.Checker, refused *commitcheck.Refused, round int, gated bool) error {
	before, err := c.Tree(ctx, j.dir)
	if err != nil {
		return fmt.Errorf("commit rewrite round %d: %w", round, err)
	}
	if err := c.Undo(ctx, j.dir, j.g.Plan.Branch, refused); err != nil {
		return fmt.Errorf("commit rewrite round %d: %w (refused because %w)", round, err, refused)
	}
	prompt := fmt.Sprintf("afm refused the push (round %d of %d): %v\n\n"+
		"afm undid those commits and every later one; their changes are staged (git status shows them). "+
		"Commit them again, in one commit or several, each subject shaped %s with KEY %s. "+
		"Change no file. Never push, rebase or force push. End with your afm-report block.",
		round, commitRounds, refused, refused.Template, refused.Key)
	res, err := j.a.Resume(ctx, runtime.Request{Dir: j.dir, SessionID: j.session, Prompt: prompt, Agent: runtime.BuilderFor(j.g.Ticket.Key)})
	switch {
	case err != nil:
		return fmt.Errorf("commit rewrite round %d: builder failed: %w", round, err)
	case res.Report == nil:
		return fmt.Errorf("commit rewrite round %d: builder ended with no afm-report block", round)
	case res.Report.Status != "done":
		return fmt.Errorf("commit rewrite round %d: builder reported %s: %s", round, res.Report.Status, res.Report.Summary)
	}
	if !gated {
		return nil
	}
	after, err := c.Tree(ctx, j.dir)
	if err != nil {
		return fmt.Errorf("commit rewrite round %d: %w", round, err)
	}
	if after != before {
		return fmt.Errorf("commit rewrite round %d: the rewrite changed files, so it is not the work the review passed", round)
	}
	return nil
}
