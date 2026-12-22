package commandtracker

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// AssignAs gives key the assignee of from, then reads it back. A program
// with no assign method is unsupported.
func (t *Tracker) AssignAs(ctx context.Context, key, from string) (tracker.Ticket, error) {
	owner, err := t.Get(ctx, from)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("assign %s as %s: %w", key, from, err)
	}
	if owner.Assignee == "" {
		return tracker.Ticket{}, fmt.Errorf("assign %s as %s: %w", key, from, tracker.ErrNoAssignee)
	}
	err = t.call(ctx, "assign", map[string]string{"key": key, "assignee": owner.Assignee}, &done{})
	if errors.Is(err, errBadRequest) {
		return tracker.Ticket{}, fmt.Errorf("assign %s as %s: %w: %w", key, from, tracker.ErrUnsupported, err)
	}
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("assign %s as %s: %w", key, from, err)
	}
	got, err := t.Get(ctx, key)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("assign %s as %s: read back: %w", key, from, err)
	}
	if got.Assignee != owner.Assignee {
		return got, fmt.Errorf("assign %s as %s: reads back assigned to %q, want %q: %w",
			key, from, got.Assignee, owner.Assignee, tracker.ErrReadBack)
	}
	return got, nil
}
