package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ReworkOptions are a request to send a ticket's open pull request back to
// its builder. Note is the builder's instruction and is required; By is who
// asks (the UI's name when empty).
type ReworkOptions struct {
	Note string `json:"note"`
	By   string `json:"by,omitempty"`
}

// ReworkResult is a rework as recorded: the run that has the pull request
// open, which takes it at its next poll, and the round it will be of the
// rounds a ticket gets before it is held for a person.
type ReworkResult struct {
	Ticket string `json:"ticket"`
	RunID  int64  `json:"run_id"`
	PR     int    `json:"pr"`
	By     string `json:"by"`
	Note   string `json:"note"`
	Round  int    `json:"round"`
	Rounds int    `json:"rounds"`
}

// Reworker is a Backend that can send a ticket's open pull request back to
// its builder with a note, as one more round of the requested-changes
// flow. A ticket whose pull request is merged, closed or not open, or
// whose run is not running, is refused with an error wrapping ErrConflict.
type Reworker interface {
	Rework(ctx context.Context, run RunRef, key string, o ReworkOptions) (ReworkResult, error)
}

func (s *Server) rework(w http.ResponseWriter, r *http.Request) {
	rb, ok := s.b.(Reworker)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot send pull requests back: %w", ErrNotFound))
		return
	}
	var o ReworkOptions
	if !decode(w, r, &o) {
		return
	}
	if o.Note = strings.TrimSpace(o.Note); o.Note == "" {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "a note for the builder is required"})
		return
	}
	o.By = who(r, o.By)
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		res, err := rb.Rework(r.Context(), run, r.PathValue("key"), o)
		s.answer(w, res, err)
	})
}

// Rework sends a ticket's open pull request back to its builder with a note.
func (c *Client) Rework(ctx context.Context, run RunRef, key string, o ReworkOptions) (ReworkResult, error) {
	var res ReworkResult
	return res, c.do(ctx, http.MethodPost, "/tickets/"+url.PathEscape(key)+"/rework", runQuery(run), o, &res)
}
