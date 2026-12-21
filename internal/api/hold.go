package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// HoldOptions are an operator's afm hold of a ticket: why, and who (the
// UI's name when empty).
type HoldOptions struct {
	Reason string `json:"reason"`
	By     string `json:"by,omitempty"`
}

// HoldResult is a hold as asked: the run that holds the ticket at its next
// poll, and what the ticket was doing, queued or building.
type HoldResult struct {
	Ticket string `json:"ticket"`
	RunID  int64  `json:"run_id"`
	By     string `json:"by"`
	Reason string `json:"reason"`
	Was    string `json:"was"`
}

// TicketHolder is a Backend that can hold a queued, building or stalled
// ticket in a running run: the run holds it at its next poll, stopping its
// builder cleanly, and goes on with the rest. A ticket in any other state,
// or a run not running, is refused with an error wrapping ErrConflict.
type TicketHolder interface {
	HoldTicket(ctx context.Context, run RunRef, key string, o HoldOptions) (HoldResult, error)
}

func (s *Server) holdTicket(w http.ResponseWriter, r *http.Request) {
	th, ok := s.b.(TicketHolder)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot hold tickets: %w", ErrNotFound))
		return
	}
	var o HoldOptions
	if !decode(w, r, &o) {
		return
	}
	o.Reason = strings.TrimSpace(o.Reason)
	if o.Reason == "" {
		s.answer(w, nil, fmt.Errorf("say why the ticket is held: %w", ErrInvalid))
		return
	}
	o.By = who(r, o.By)
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		res, err := th.HoldTicket(r.Context(), run, r.PathValue("key"), o)
		s.answer(w, res, err)
	})
}

// HoldTicket holds a queued or building ticket in its running run.
func (c *Client) HoldTicket(ctx context.Context, run RunRef, key string, o HoldOptions) (HoldResult, error) {
	var res HoldResult
	return res, c.do(ctx, http.MethodPost, "/tickets/"+url.PathEscape(key)+"/hold", runQuery(run), o, &res)
}
