package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// ContractReleaseOptions are an operator's release of one ticket's wait on
// a contract another writes: the waiting ticket, the writer, and
// why. By is who releases it (the UI's name when empty).
type ContractReleaseOptions struct {
	Ticket string `json:"ticket"`
	Writer string `json:"writer"`
	Why    string `json:"why"`
	By     string `json:"by,omitempty"`
}

// ContractReleaser is a Backend that can record an operator's release of a
// contract wait; a pair whose plan has no such wait is refused with an
// error wrapping ErrInvalid. The result lists the plan's releases.
type ContractReleaser interface {
	ReleaseContractWait(ctx context.Context, run RunRef, o ContractReleaseOptions) (OverlapResult, error)
}

func (s *Server) releaseContractWait(w http.ResponseWriter, r *http.Request) {
	cr, ok := s.b.(ContractReleaser)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot release contract waits: %w", ErrNotFound))
		return
	}
	var o ContractReleaseOptions
	if !decode(w, r, &o) {
		return
	}
	o.Ticket, o.Writer, o.Why = strings.TrimSpace(o.Ticket), strings.TrimSpace(o.Writer), strings.TrimSpace(o.Why)
	switch {
	case o.Ticket == "" || o.Writer == "":
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "name the ticket that waits and the writer of the contract it waits on"})
		return
	case o.Why == "":
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "say why the contract wait is released"})
		return
	}
	o.By = who(r, o.By)
	withRun(w, r.PathValue("run"), func(run RunRef) {
		res, err := cr.ReleaseContractWait(r.Context(), run, o)
		s.answer(w, res, err)
	})
}

// ReleaseContractWait records an operator's release of one ticket's wait
// on a contract another writes.
func (c *Client) ReleaseContractWait(ctx context.Context, run RunRef, o ContractReleaseOptions) (OverlapResult, error) {
	var res OverlapResult
	return res, c.do(ctx, http.MethodPost, "/runs/"+run.String()+"/plan/contract-wait", nil, o, &res)
}
