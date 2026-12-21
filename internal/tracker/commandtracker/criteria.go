package commandtracker

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// EditCriteria edits a ticket's Acceptance criteria list. afm matches and
// edits the list itself, then sends the whole new list to the program's
// set_criteria, which writes it wherever the tracker keeps criteria. The
// ticket is read back and the edit fails unless its description's criteria
// carry every Add and no Remove. A Remove matching no criterion writes
// nothing and wraps tracker.ErrNoCriterion; a program without set_criteria
// replies bad_request, which wraps tracker.ErrUnsupported.
func (t *Tracker) EditCriteria(ctx context.Context, key string, e tracker.CriteriaEdit) error {
	before, err := t.get(ctx, key)
	if err != nil {
		return fmt.Errorf("edit %s's criteria: %w", key, err)
	}
	items, err := tracker.EditItems(tracker.CriteriaItems(before.Description), e)
	if err != nil {
		return fmt.Errorf("edit %s's criteria: %w", key, err)
	}
	err = t.call(ctx, "set_criteria", map[string]any{"key": key, "criteria": items}, &done{})
	if errors.Is(err, errBadRequest) {
		return fmt.Errorf("edit %s's criteria: %w: %w", key, tracker.ErrUnsupported, err)
	}
	if err != nil {
		return fmt.Errorf("edit %s's criteria: %w", key, err)
	}
	got, err := t.get(ctx, key)
	if err != nil {
		return fmt.Errorf("edit %s's criteria: read back: %w", key, err)
	}
	if err := tracker.CheckEdited(tracker.CriteriaItems(got.Description), e); err != nil {
		return fmt.Errorf("edit %s's criteria: %w", key, err)
	}
	return nil
}
