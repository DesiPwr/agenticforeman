package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// AnswerPersonDecisionApplied answers an open decision with option,
// 1-based, and marks it applied by the same person with the same note, in
// one update: a resume that goes past the decision has carried
// it out, and no run may apply it in between. One no longer open is
// refused with ErrClosed.
func (s *Store) AnswerPersonDecisionApplied(ctx context.Context, id int64, option int, note, by string) (PersonDecision, error) {
	what := fmt.Sprintf("answer decision %d as applied", id)
	d, err := s.PersonDecisionByID(ctx, id)
	if err != nil {
		return PersonDecision{}, err
	}
	if option < 1 || option > len(d.Options) {
		return PersonDecision{}, fmt.Errorf("%s: option %d is not one of its %d options", what, option, len(d.Options))
	}
	if strings.TrimSpace(by) == "" {
		return PersonDecision{}, fmt.Errorf("%s: who answered is required", what)
	}
	now := s.now().UTC().Format(timeLayout)
	// The state in the WHERE keeps an answer given meanwhile standing.
	err = execOne(ctx, s.db, what,
		`UPDATE person_decisions SET state = ?, answer = ?, note = ?, answered_by = ?, answered_at = ?,
		 applied_at = ?, applied_by = ?, applied_note = ?, apply_error = '' WHERE id = ? AND state = ?`,
		PersonDecisionAnswered, option, note, by, now, now, by, note, id, PersonDecisionOpen)
	if errors.Is(err, ErrNotFound) {
		return PersonDecision{}, fmt.Errorf("%s: answered already: %w", what, ErrClosed)
	}
	if err != nil {
		return PersonDecision{}, err
	}
	return s.PersonDecisionByID(ctx, id)
}
