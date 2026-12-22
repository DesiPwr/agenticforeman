package tracker

import (
	"context"
	"errors"
)

// ErrNoAssignee is returned, wrapped, when the ticket to take an assignee
// from has none.
var ErrNoAssignee = errors.New("no assignee")

// Assigner assigns a ticket to whoever another ticket is assigned to, such
// as new work to its epic's assignee, and reads it back. It is apart from
// Tracker because not every tracker names people.
type Assigner interface {
	AssignAs(ctx context.Context, key, from string) (Ticket, error)
}
