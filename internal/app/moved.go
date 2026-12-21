package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// maxMoves bounds how many moves a ticket's page follows to the run that
// holds it now, so a loop in the records cannot hang it.
const maxMoves = 20

// holder is the run that holds t now, following its moves, and t's state
// there; the state is empty when that run has not recorded it yet.
func (b *backend) holder(ctx context.Context, t store.Ticket) (int64, string, error) {
	cur := t
	for range maxMoves {
		if cur.State != scheduler.StateMoved || cur.MovedTo == 0 {
			return cur.RunID, cur.State, nil
		}
		next, err := b.st.GetTicket(ctx, cur.MovedTo, t.Key)
		if errors.Is(err, store.ErrNotFound) {
			return cur.MovedTo, "", nil
		}
		if err != nil {
			return 0, "", err //nolint:wrapcheck // store errors say what failed
		}
		cur = next
	}
	return cur.RunID, cur.State, nil
}

// movedText names each of tickets that moved to another run, as
// "DEV-50 moved to run 9; DEV-51 moved to run 10", empty when none did.
func movedText(tickets []store.Ticket) string {
	var parts []string
	for _, t := range tickets {
		if t.State == scheduler.StateMoved {
			parts = append(parts, fmt.Sprintf("%s %s", t.Key, scheduler.StateText(t)))
		}
	}
	return strings.Join(parts, "; ")
}
