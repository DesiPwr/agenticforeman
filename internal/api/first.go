package api

import (
	"context"
	"fmt"
	"net/http"
)

// FirstOptions mark tickets already in a run first, so each takes
// the next free builder ahead of the run's unmarked tickets, or with Clear
// take the mark off them. By is who (the UI's name when empty).
type FirstOptions struct {
	Tickets []string `json:"tickets"`
	Clear   bool     `json:"clear,omitempty"`
	By      string   `json:"by,omitempty"`
}

// FirstResult is the run and every ticket marked first in it after the
// call, sorted.
type FirstResult struct {
	RunID int64    `json:"run_id"`
	First []string `json:"first"`
}

// TicketFirster is a Backend that can mark tickets first in a run. A
// ticket not in the run is refused with an error wrapping ErrNotFound; a
// run planned and not started, or ended and not continuable, with one
// wrapping ErrConflict.
type TicketFirster interface {
	MarkFirst(ctx context.Context, run RunRef, o FirstOptions) (FirstResult, error)
}

func (s *Server) markFirst(w http.ResponseWriter, r *http.Request) {
	tf, ok := s.b.(TicketFirster)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot mark tickets first: %w", ErrNotFound))
		return
	}
	var o FirstOptions
	if !decode(w, r, &o) {
		return
	}
	keys, err := CleanTickets(o.Tickets)
	if err == nil && len(keys) == 0 {
		err = fmt.Errorf("name a ticket to mark first: %w", ErrInvalid)
	}
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	o.Tickets, o.By = keys, who(r, o.By)
	withRun(w, r.PathValue("run"), func(run RunRef) {
		got, err := tf.MarkFirst(r.Context(), run, o)
		s.answer(w, got, err)
	})
}

// MarkFirst marks tickets first in a run, or clears their mark.
func (c *Client) MarkFirst(ctx context.Context, run RunRef, o FirstOptions) (FirstResult, error) {
	var res FirstResult
	return res, c.do(ctx, http.MethodPost, "/runs/"+run.String()+"/first", nil, o, &res)
}
