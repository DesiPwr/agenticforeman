package scheduler

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/commitcheck"
)

// commitRounds is how many times a push refused for its commit subjects goes
// back to the builder before the ticket stalls.
const commitRounds = 2

// Commits rewrites a branch's commits refused for their subjects.
// *commitcheck.Checker is one.
type Commits interface {
	// Undo takes the branch back to before its oldest refused commit,
	// keeping the work staged.
	Undo(ctx context.Context, dir, branch string, r *commitcheck.Refused) error
	// Tree is the tree HEAD in dir commits.
	Tree(ctx context.Context, dir string) (string, error)
}

// rewriteCommits has the builder commit its work again with subjects in the
// template's shape, after a push was refused for them. afm undoes the
// commits, since builders may not reset, and then holds the rewrite to the
// same files: the review gate passed that tree, not another.
func (j *job) rewriteCommits(ctx context.Context, refused *commitcheck.Refused, round int) error {
	c := j.lane().Commits
	if c == nil || j.session == "" {
		return fmt.Errorf("the push was refused and there is no builder to rewrite the commits: %w", refused)
	}
	before, err := c.Tree(ctx, j.sb.Dir)
	if err != nil {
		return fmt.Errorf("commit rewrite round %d: %w", round, err)
	}
	if err := c.Undo(ctx, j.sb.Dir, j.sb.Branch, refused); err != nil {
		return fmt.Errorf("commit rewrite round %d: %w (refused because %w)", round, err, refused)
	}
	prompt := fmt.Sprintf("afm refused the push (round %d of %d): %v\n\n"+
		"afm undid those commits and every later one; their changes are staged (git status shows them). "+
		"Commit them again, in one commit or several, each subject shaped %s with KEY %s. "+
		"Change no file: afm checks the work is the one the review passed. "+
		"Never push, rebase or force push. End with your afm-report block.",
		round, commitRounds, refused, refused.Template, refused.Key)
	res, err := j.resumeAnswered(ctx, prompt)
	switch {
	case unanswered(err):
		return fmt.Errorf("commit rewrite round %d: %w", round, err)
	case err != nil:
		return fmt.Errorf("commit rewrite round %d: builder failed: %w", round, err)
	case res.Report == nil:
		return fmt.Errorf("commit rewrite round %d: builder ended with no afm-report block", round)
	case res.Report.Status != "done":
		return fmt.Errorf("commit rewrite round %d: builder reported %s: %s", round, res.Report.Status, res.Report.Summary)
	}
	after, err := c.Tree(ctx, j.sb.Dir)
	if err != nil {
		return fmt.Errorf("commit rewrite round %d: %w", round, err)
	}
	if after != before {
		return fmt.Errorf("commit rewrite round %d: the rewrite changed files, so it is not the work the review passed", round)
	}
	return nil
}

// asRefused is the commit refusal err wraps, if it does.
func asRefused(err error) (*commitcheck.Refused, bool) {
	var r *commitcheck.Refused
	return r, errors.As(err, &r)
}
