package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// DropOptions are an operator's afm drop of a ticket: why, and who (the
// UI's name when empty).
type DropOptions struct {
	Reason string `json:"reason"`
	By     string `json:"by,omitempty"`
}

// DropResult is a drop as asked: the run that drops the ticket at its next
// poll, what the ticket was, queued or held, and its open pull request, if
// any, which makes the run ask in the inbox rather than drop it.
type DropResult struct {
	Ticket string `json:"ticket"`
	RunID  int64  `json:"run_id"`
	By     string `json:"by"`
	Reason string `json:"reason"`
	Was    string `json:"was"`
	PR     int    `json:"pr,omitempty"`
}

// TicketDropper is a Backend that can drop a queued, held or stalled
// ticket from a running run: the run takes it out at its next
// poll and moves it back to the tracker's ready state. A ticket in any other state, or a run not running,
// is refused with an error wrapping ErrConflict.
type TicketDropper interface {
	DropTicket(ctx context.Context, run RunRef, key string, o DropOptions) (DropResult, error)
}

func (s *Server) dropTicket(w http.ResponseWriter, r *http.Request) {
	td, ok := s.b.(TicketDropper)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot drop tickets: %w", ErrNotFound))
		return
	}
	var o DropOptions
	if !decode(w, r, &o) {
		return
	}
	o.Reason = strings.TrimSpace(o.Reason)
	if o.Reason == "" {
		s.answer(w, nil, fmt.Errorf("say why the ticket is dropped: %w", ErrInvalid))
		return
	}
	o.By = who(r, o.By)
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		res, err := td.DropTicket(r.Context(), run, r.PathValue("key"), o)
		s.answer(w, res, err)
	})
}

// DropTicket drops a queued or held ticket from its running run.
func (c *Client) DropTicket(ctx context.Context, run RunRef, key string, o DropOptions) (DropResult, error) {
	var res DropResult
	return res, c.do(ctx, http.MethodPost, "/tickets/"+url.PathEscape(key)+"/drop", runQuery(run), o, &res)
}
