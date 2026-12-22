package githubtracker

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// AssignAs gives key the first assignee of from, and only an assignee: who
// wrote an unassigned issue does not own the work under it.
func (t *Tracker) AssignAs(ctx context.Context, key, from string) (tracker.Ticket, error) {
	src, err := t.getKey(ctx, from)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("assign %s as %s: %w", key, from, err)
	}
	if len(src.Assignees) == 0 {
		return tracker.Ticket{}, fmt.Errorf("assign %s as %s: %w", key, from, tracker.ErrNoAssignee)
	}
	tk, err := t.Get(ctx, key)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("assign %s as %s: %w", key, from, err)
	}
	got, err := t.assign(ctx, tk, src.Assignees[0].Login)
	if err != nil {
		return got, fmt.Errorf("assign %s as %s: %w", key, from, err)
	}
	return got, nil
}

// AssignAs assigns within one repository, where the logins are known.
func (r *Router) AssignAs(ctx context.Context, key, from string) (tracker.Ticket, error) {
	t, err := r.sameRepo(ctx, key, from)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("assign %s as %s: %w", key, from, err)
	}
	return t.AssignAs(ctx, key, from)
}
