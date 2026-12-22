package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// RepairReleaseOptions are an operator's afm repair release of a repo: why
// its tickets stop waiting for the fix of its red base, and who (the UI's
// name when empty).
type RepairReleaseOptions struct {
	Repo   string `json:"repo"`
	Reason string `json:"reason"`
	By     string `json:"by,omitempty"`
}

// RepairReleaseResult is a release as recorded: the repo and base still
// red, and the fix its tickets no longer wait for.
type RepairReleaseResult struct {
	Repo   string `json:"repo"`
	Base   string `json:"base"`
	Fix    string `json:"fix,omitempty"`
	By     string `json:"by"`
	Reason string `json:"reason"`
}

// RepairReleaser is a Backend that can release a repo's tickets from
// waiting for the fix of its red base. A repo with no repair under way is
// refused with an error wrapping ErrNotFound, and one released already
// with one wrapping ErrConflict.
type RepairReleaser interface {
	ReleaseRepair(ctx context.Context, repo string, o RepairReleaseOptions) (RepairReleaseResult, error)
}

func (s *Server) releaseRepair(w http.ResponseWriter, r *http.Request) {
	rr, ok := s.b.(RepairReleaser)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot release repairs: %w", ErrNotFound))
		return
	}
	var o RepairReleaseOptions
	if !decode(w, r, &o) {
		return
	}
	o.Repo, o.Reason = strings.TrimSpace(o.Repo), strings.TrimSpace(o.Reason)
	if o.Repo == "" || o.Reason == "" {
		s.answer(w, nil, fmt.Errorf("name the repo and say why its wait is released: %w", ErrInvalid))
		return
	}
	o.By = who(r, o.By)
	res, err := rr.ReleaseRepair(r.Context(), o.Repo, o)
	s.answer(w, res, err)
}

// ReleaseRepair releases a repo's tickets from waiting for its red base's
// fix.
func (c *Client) ReleaseRepair(ctx context.Context, o RepairReleaseOptions) (RepairReleaseResult, error) {
	var res RepairReleaseResult
	return res, c.do(ctx, http.MethodPost, "/repairs/release", nil, o, &res)
}
