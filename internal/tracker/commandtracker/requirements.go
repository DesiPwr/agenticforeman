package commandtracker

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// EditRequirements edits the clause ids a ticket's Requirements section
// lists. afm works out the whole new list itself and sends it to the
// program's set_requirements, which writes it wherever the tracker keeps
// them. The ticket is read back and the edit fails unless its
// description's Requirements carry every Add and no Remove; a program
// without set_requirements replies bad_request, which wraps
// tracker.ErrUnsupported.
func (t *Tracker) EditRequirements(ctx context.Context, key string, e tracker.RequirementsEdit) error {
	before, err := t.get(ctx, key)
	if err != nil {
		return fmt.Errorf("edit %s's requirements: %w", key, err)
	}
	ids := tracker.RequirementsItems(tracker.EditRequirements(before.Description, e))
	err = t.call(ctx, "set_requirements", map[string]any{"key": key, "requirements": nonNil(ids)}, &done{})
	if errors.Is(err, errBadRequest) {
		return fmt.Errorf("edit %s's requirements: %w: %w", key, tracker.ErrUnsupported, err)
	}
	if err != nil {
		return fmt.Errorf("edit %s's requirements: %w", key, err)
	}
	got, err := t.get(ctx, key)
	if err != nil {
		return fmt.Errorf("edit %s's requirements: read back: %w", key, err)
	}
	if err := tracker.CheckRequirementsEdited(tracker.RequirementsItems(got.Description), e); err != nil {
		return fmt.Errorf("edit %s's requirements: %w", key, err)
	}
	return nil
}

func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}
