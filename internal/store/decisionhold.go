package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// holdTries bounds how often AddPersonDecisionHold tries again when the
// decision's hold changed under it.
const holdTries = 3

// errHoldMoved is a hold that changed between its read and its write.
var errHoldMoved = errors.New("its hold changed")

// AddPersonDecisionHold adds key to an open decision's tickets and to those
// it holds, and returns the decision as it now is. A ticket it holds
// already is left as it is. An answered decision is refused with
// ErrClosed: its answer was given without the ticket. The write only
// lands on the hold it read, so two tickets added at once both stay.
func (s *Store) AddPersonDecisionHold(ctx context.Context, id int64, key string) (PersonDecision, error) {
	what := fmt.Sprintf("hold %s on decision %d", key, id)
	for range holdTries {
		d, err := s.addHold(ctx, what, id, key)
		if !errors.Is(err, errHoldMoved) {
			return d, err
		}
	}
	return PersonDecision{}, fmt.Errorf("%s: %w each time", what, errHoldMoved)
}

// addHold is one try of AddPersonDecisionHold: errHoldMoved when the hold
// it read changed before its write.
func (s *Store) addHold(ctx context.Context, what string, id int64, key string) (PersonDecision, error) {
	d, err := s.PersonDecisionByID(ctx, id)
	if err != nil {
		return PersonDecision{}, err
	}
	if d.State != PersonDecisionOpen {
		return PersonDecision{}, fmt.Errorf("%s: %w", what, ErrClosed)
	}
	if slices.Contains(d.Hold, key) {
		return d, nil
	}
	old, err := jsonColumns(d.Hold)
	if err != nil {
		return PersonDecision{}, fmt.Errorf("%s: %w", what, err)
	}
	if !slices.Contains(d.Tickets, key) {
		d.Tickets = append(d.Tickets, key)
	}
	d.Hold = append(d.Hold, key)
	cols, err := jsonColumns(d.Tickets, d.Hold)
	if err != nil {
		return PersonDecision{}, fmt.Errorf("%s: %w", what, err)
	}
	err = execOne(ctx, s.db, what, `UPDATE person_decisions SET tickets = ?, hold = ? WHERE id = ? AND state = ? AND hold = ?`,
		cols[0], cols[1], id, PersonDecisionOpen, old[0])
	if errors.Is(err, ErrNotFound) {
		return PersonDecision{}, errHoldMoved
	}
	if err != nil {
		return PersonDecision{}, err
	}
	return d, nil
}
