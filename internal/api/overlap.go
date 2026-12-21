package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// OverlapOptions are an operator's class of one overlap of a run's plan: its
// two tickets, the surface, additive or defining, and why. A defining class
// names its first ticket the definer. By is who classes it (the UI's name
// when empty).
type OverlapOptions struct {
	Tickets []string `json:"tickets"`
	Surface string   `json:"surface"`
	Class   string   `json:"class"`
	Why     string   `json:"why"`
	By      string   `json:"by,omitempty"`
}

// OverlapResult is the class as recorded: the run, and its overlaps as
// afm status lists them.
type OverlapResult struct {
	RunID int64  `json:"run_id"`
	Text  string `json:"text"`
}

// OverlapClasser is a Backend that can record an operator's class of an
// overlap; a pair the plan does not have is refused with an error wrapping
// ErrInvalid.
type OverlapClasser interface {
	ClassOverlap(ctx context.Context, run RunRef, o OverlapOptions) (OverlapResult, error)
}

func (s *Server) classOverlap(w http.ResponseWriter, r *http.Request) {
	oc, ok := s.b.(OverlapClasser)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot class overlaps: %w", ErrNotFound))
		return
	}
	var o OverlapOptions
	if !decode(w, r, &o) {
		return
	}
	o.Why, o.Surface = strings.TrimSpace(o.Why), strings.TrimSpace(o.Surface)
	switch {
	case len(o.Tickets) != 2:
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "name the overlap's two tickets"})
		return
	case o.Surface == "":
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "name the surface they overlap on"})
		return
	case o.Why == "":
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "say why the overlap is classed so"})
		return
	}
	o.By = who(r, o.By)
	withRun(w, r.PathValue("run"), func(run RunRef) {
		res, err := oc.ClassOverlap(r.Context(), run, o)
		s.answer(w, res, err)
	})
}

// ClassOverlap records an operator's class of one overlap of a run's plan.
func (c *Client) ClassOverlap(ctx context.Context, run RunRef, o OverlapOptions) (OverlapResult, error) {
	var res OverlapResult
	return res, c.do(ctx, http.MethodPost, "/runs/"+run.String()+"/plan/overlap", nil, o, &res)
}
