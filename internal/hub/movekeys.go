package hub

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
)

// checkBuilderRequest is r as a person is asked it, or why it is refused.
// A move names tracker keys the tracker can read, or the decision numbers
// of the run's ticket requests that file tickets: a builder once
// asked "to 69", and a decision number that files no ticket reached
// the operator twice. Only the conductor holds the tracker, so
// it reads the keys.
func (s *Server) checkBuilderRequest(ctx context.Context, r decision.Request) (decision.Request, error) {
	if err := decision.CheckRequest(r); err != nil {
		return r, err //nolint:wrapcheck // dispatch adds the tool name
	}
	if r.Criterion == "" || len(r.MoveTo) == 0 {
		return r, nil
	}
	r, err := decision.ResolveMoves(ctx, s.st, s.id.RunID, r)
	if err != nil {
		return r, err //nolint:wrapcheck // its errors say why
	}
	keys := r.MoveKeys()
	if len(keys) == 0 {
		return r, nil
	}
	return r, s.checkKeys(ctx, keys)
}

// checkKeys asks the conductor to read keys in the tracker and waits for
// its answer, refusing each key it could not read.
func (s *Server) checkKeys(ctx context.Context, keys []string) error {
	id, err := decision.AskKeys(ctx, s.st, s.id.RunID, s.id.Ticket, s.id.Agent, keys)
	if err != nil {
		return err //nolint:wrapcheck // its errors say what failed
	}
	if s.keysWaiting != nil {
		s.keysWaiting(id)
	}
	read, err := s.awaitKeys(ctx, id)
	if err != nil {
		return err
	}
	if len(read.Unreadable) == 0 {
		return nil
	}
	var why []string
	for _, u := range read.Unreadable {
		why = append(why, fmt.Sprintf("move_to names %s, which the tracker cannot read: %s", u.Key, u.Why))
	}
	return fmt.Errorf("%s; name the tracker key of the ticket it moves to, or the decision number a ticket_request "+
		"of this run returned for a ticket it files", strings.Join(why, "; "))
}

// awaitKeys waits for the conductor's answer to ask id, which it gives at
// its next poll.
func (s *Server) awaitKeys(ctx context.Context, id int64) (decision.KeysRead, error) {
	deadline := time.Now().Add(cmp.Or(s.keysWait, 3*time.Minute))
	t := time.NewTicker(cmp.Or(s.checkPoll, time.Second))
	defer t.Stop()
	for {
		read, ok, err := decision.KeysAnswer(ctx, s.st, s.id.RunID, id)
		if err != nil || ok {
			return read, err //nolint:wrapcheck // its errors say what failed
		}
		if time.Now().After(deadline) {
			return decision.KeysRead{}, errors.New("afm's conductor did not check the tickets the request moves to; ask again")
		}
		select {
		case <-ctx.Done():
			return decision.KeysRead{}, fmt.Errorf("stopped waiting for afm to check the tickets the request moves to: %w", ctx.Err())
		case <-t.C:
		}
	}
}
