package scheduler

import "errors"

// ErrTakenBack is a worker build ended because the conductor took the
// ticket's lease back from its machine: the machine went
// offline, said it was going away, or was paused. The ticket is not
// stalled; it builds again on another machine with capacity, or on the
// conductor, from the branch the machine last pushed (buildRemotely).
var ErrTakenBack = errors.New("the ticket was taken back from its worker machine")

// EventMoved is written when a ticket leaves one machine for another: its
// body is a MovedBody.
const EventMoved = "ticket_moved"

// MovedBody says where a ticket went, from where, and why.
type MovedBody struct {
	From string `json:"from"`
	To   string `json:"to"`
	Why  string `json:"why"`
}
