package scheduler

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// asHookRefused is the pre-push hook refusal err wraps, if it does.
func asHookRefused(err error) (*github.HookRefused, bool) {
	var r *github.HookRefused
	return r, errors.As(err, &r)
}

// fixHookFindings has the builder fix what the repo's pre-push hook found
// in the change, then puts the fix through the review gate, which runs the
// ticket's checks, so the push that follows is judged as any other
// to resume, stalls the ticket with the hook's findings.
func (j *job) fixHookFindings(ctx context.Context, refused *github.HookRefused, round int) error {
	rounds := j.s.ciRounds()
	if round > rounds {
		return fmt.Errorf("the repo's pre-push hook still refused the push after %d fix rounds:\n%s", rounds, refused.Findings)
	}
	if j.session == "" {
		return fmt.Errorf("the repo's pre-push hook refused the push and there is no builder session to resume:\n%s", refused.Findings)
	}
	j.s.log.Info("push refused by the repo's pre-push hook; back to the builder", "ticket", j.t.Key, "round", round)
	prompt := fmt.Sprintf("The repo's pre-push hook refused afm's push of your branch (fix round %d of %d). It said:\n\n%s\n\n"+
		"Fix what it found in your change, make sure the repo's checks pass here, and commit. "+
		"Never push, rebase or force push: afm runs the checks and pushes again. End with your afm-report block.",
		round, rounds, refused.Findings)
	res, err := j.resumeAnswered(ctx, prompt)
	switch {
	case unanswered(err):
		return fmt.Errorf("pre-push hook fix round %d: %w", round, err)
	case err != nil:
		return fmt.Errorf("pre-push hook fix round %d: builder failed: %w", round, err)
	case res.Report == nil:
		return fmt.Errorf("pre-push hook fix round %d: builder ended with no afm-report block", round)
	case res.Report.Status != "done":
		return fmt.Errorf("pre-push hook fix round %d: builder reported %s: %s", round, res.Report.Status, res.Report.Summary)
	}
	if err := j.review(ctx); err != nil {
		return fmt.Errorf("review after pre-push hook fix round %d: %w", round, err)
	}
	return nil
}
