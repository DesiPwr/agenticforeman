package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/DesiPwr/agenticforeman/internal/setup"
)

// setup answers GET /setup: the same report afm setup --check prints, for
// the server answering.
func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Setup == nil {
		s.answer(w, nil, fmt.Errorf("this server has no setup to report: %w", ErrNotFound))
		return
	}
	report, err := s.cfg.Setup(r.Context(), nil)
	s.answer(w, report, err)
}

// SetupEvent is one event of GET /setup/stream: the report so far, while
// rows are still checking, then the whole report, or why it could not be
// made.
type SetupEvent struct {
	Progress *setup.Report `json:"progress,omitempty"`
	Report   *setup.Report `json:"report,omitempty"`
	Error    string        `json:"error,omitempty"`
}

// setupStream answers GET /setup/stream with server-sent events: a
// progress event with the report each time a row's check ends, so the
// Setup page fills in row by row, then a done event.
func (s *Server) setupStream(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Setup == nil {
		s.answer(w, nil, fmt.Errorf("this server has no setup to report: %w", ErrNotFound))
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "streaming is not supported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	// The checks tell progress one at a time, so the writes never overlap.
	send := func(kind string, ev SetupEvent) {
		b, err := json.Marshal(ev)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		flusher.Flush()
	}
	report, err := s.cfg.Setup(r.Context(), func(p setup.Report) { send("progress", SetupEvent{Progress: &p}) })
	done := SetupEvent{Report: &report}
	if err != nil {
		done = SetupEvent{Error: err.Error()}
	}
	send("done", done)
}

// Setup is the server's setup, checked as afm setup --check does.
func (c *Client) Setup(ctx context.Context) (setup.Report, error) {
	var r setup.Report
	return r, c.do(ctx, http.MethodGet, "/setup", nil, nil, &r)
}
