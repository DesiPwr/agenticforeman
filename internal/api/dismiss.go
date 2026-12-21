package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// DismissOptions are a request to take a held or stalled ticket's item out
// of the inbox. Reason is required; By is who asks (the UI's name when
// empty).
type DismissOptions struct {
	Reason string `json:"reason"`
	By     string `json:"by,omitempty"`
}

// DismissResult is a dismissal as recorded: the item, and the run and
// ticket it was of.
type DismissResult struct {
	ID     string `json:"id"`
	RunID  int64  `json:"run_id"`
	Ticket string `json:"ticket"`
	By     string `json:"by"`
	Reason string `json:"reason"`
}

// InboxDismisser is a Backend that can dismiss a held or stalled ticket's
// inbox item, by its ID. An item not of a held or stalled ticket is refused
// with an error wrapping ErrConflict, and an unknown one ErrNotFound.
type InboxDismisser interface {
	DismissInbox(ctx context.Context, id string, o DismissOptions) (DismissResult, error)
}

func (s *Server) dismissInbox(w http.ResponseWriter, r *http.Request) {
	db, ok := s.b.(InboxDismisser)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot dismiss inbox items: %w", ErrNotFound))
		return
	}
	var o DismissOptions
	if !decode(w, r, &o) {
		return
	}
	if o.Reason = strings.TrimSpace(o.Reason); o.Reason == "" {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "a reason for dismissing it is required"})
		return
	}
	o.By = who(r, o.By)
	res, err := db.DismissInbox(r.Context(), r.PathValue("id"), o)
	s.answer(w, res, err)
}

// DismissInbox takes a held or stalled ticket's item out of the inbox.
func (c *Client) DismissInbox(ctx context.Context, id string, o DismissOptions) (DismissResult, error) {
	var res DismissResult
	return res, c.do(ctx, http.MethodPost, "/inbox/"+url.PathEscape(id)+"/dismiss", nil, o, &res)
}
