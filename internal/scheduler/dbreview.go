package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/plan"
)

// dbRounds is how many times a schema change the DB agent refuses goes back
// to the builder before the ticket stalls.
const dbRounds = 2

// dbReview has the DB agent review what the branch changes inside DB-owned
// surfaces, if anything, and returns why it refused, if it did. A refusal in
// the last round, or one the conductor made because the DB agent decided
// nothing, is an error: the ticket stalls rather than loop.
func (j *job) dbReview(ctx context.Context, round int) (string, bool, error) {
	s, schema := j.s, j.lane().Schema
	if s.d.DB == nil || schema == nil {
		return "", false, nil
	}
	files, diff, err := schema.SchemaChange(ctx, j.t.Key, j.sb.Dir, j.sb.Branch)
	if err != nil {
		return "", false, fmt.Errorf("read the schema change: %w", err)
	}
	if len(files) == 0 {
		return "", false, nil
	}
	t := plan.Ticket{Key: j.t.Key, Title: j.t.Title, Description: j.t.Description}
	ru, err := s.d.DB.ReviewChange(ctx, plan.SchemaChange{Ticket: t, Files: files, Diff: diff})
	if err != nil {
		return "", false, fmt.Errorf("DB agent review: %w", err)
	}
	if ru.Decision == plan.RulingApproved {
		s.log.Info("schema change approved", "ticket", j.t.Key, "reason", ru.Reason)
		return "", false, nil
	}
	if ru.ByConductor || round > dbRounds {
		return "", false, fmt.Errorf("the DB agent refused the change to %s: %s", strings.Join(files, ", "), ru.Reason)
	}
	s.log.Info("schema change refused; back to the builder", "ticket", j.t.Key, "reason", ru.Reason, "round", round)
	return ru.Reason, true, nil
}

// fixSchema resumes the builder with the DB agent's reason.
func (j *job) fixSchema(ctx context.Context, why string, round int) error {
	if j.session == "" {
		return errors.New("the DB agent refused the schema change and there is no builder session to resume: " + why)
	}
	prompt := fmt.Sprintf("The DB agent refused your schema change before the push (round %d of %d): %s\n\n"+
		"Change it so the DB agent can approve it, make sure the repo's checks pass here, and commit. "+
		"Never push, rebase or force push: afm pushes once the DB agent approves. End with your afm-report block.", round, dbRounds, why)
	res, err := j.resumeAnswered(ctx, prompt)
	switch {
	case unanswered(err):
		return fmt.Errorf("schema fix round %d: %w", round, err)
	case err != nil:
		return fmt.Errorf("schema fix round %d: builder failed: %w", round, err)
	case res.Report == nil:
		return fmt.Errorf("schema fix round %d: builder ended with no afm-report block", round)
	case res.Report.Status != "done":
		return fmt.Errorf("schema fix round %d: builder reported %s: %s", round, res.Report.Status, res.Report.Summary)
	}
	return nil
}
