package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// RecommendPersonDecision replaces an open decision's recommended option
// and its reason, as the architect judged it. An option the
// decision lacks, or no reason, is refused; a decision no longer open is
// refused with ErrClosed, since a person may already have read it.
func (s *Store) RecommendPersonDecision(ctx context.Context, id int64, option int, reason string) error {
	what := fmt.Sprintf("recommend option %d for decision %d", option, id)
	d, err := s.PersonDecisionByID(ctx, id)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	switch {
	case option < 1 || option > len(d.Options):
		return fmt.Errorf("%s: it has options 1 to %d", what, len(d.Options))
	case strings.TrimSpace(reason) == "":
		return fmt.Errorf("%s: a recommendation needs its reason", what)
	}
	err = execOne(ctx, s.db, what, `UPDATE person_decisions SET recommended = ?, reason = ? WHERE id = ? AND state = ?`,
		option, reason, id, PersonDecisionOpen)
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("%s: no longer open: %w", what, ErrClosed)
	}
	return err
}
