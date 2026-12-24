package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
)

// InboxCriteriaEdit is the inbox kind of a change to a ticket's acceptance
// criteria that afm could not write; it stays until the operator marks it
// made or a retry writes it.
const InboxCriteriaEdit = "criteria_edit"

// CriteriaEditOptions is who closes, or retries, a pending criteria edit.
type CriteriaEditOptions struct {
	By string `json:"by,omitempty"`
}

// CriteriaEditResult is a criteria edit closed.
type CriteriaEditResult struct {
	ID     int64  `json:"id"`
	Ticket string `json:"ticket"`
	By     string `json:"by"`
}

// CriteriaEditCloser is a Backend that keeps the criteria edits afm could
// not write. An unknown id wraps ErrNotFound; one closed already, or a retry
// that fails, ErrConflict.
type CriteriaEditCloser interface {
	MarkCriteriaEditMade(ctx context.Context, id int64, by string) (CriteriaEditResult, error)
	RetryCriteriaEdit(ctx context.Context, id int64, by string) (CriteriaEditResult, error)
}

func (s *Server) criteriaEditMade(w http.ResponseWriter, r *http.Request) {
	s.closeCriteriaEdit(w, r, CriteriaEditCloser.MarkCriteriaEditMade)
}

func (s *Server) criteriaEditRetry(w http.ResponseWriter, r *http.Request) {
	s.closeCriteriaEdit(w, r, CriteriaEditCloser.RetryCriteriaEdit)
}

func (s *Server) closeCriteriaEdit(w http.ResponseWriter, r *http.Request,
	call func(CriteriaEditCloser, context.Context, int64, string) (CriteriaEditResult, error)) {
	c, ok := s.b.(CriteriaEditCloser)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server keeps no criteria edits: %w", ErrNotFound))
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.answer(w, nil, fmt.Errorf("%q is not a criteria edit id: %w", r.PathValue("id"), ErrInvalid))
		return
	}
	var o CriteriaEditOptions
	if !decode(w, r, &o) {
		return
	}
	res, err := call(c, r.Context(), id, who(r, o.By))
	s.answer(w, res, err)
}

// MarkCriteriaEditMade records that a person made pending edit id by hand.
func (c *Client) MarkCriteriaEditMade(ctx context.Context, id int64, by string) (CriteriaEditResult, error) {
	return c.criteriaEdit(ctx, id, "made", by)
}

// RetryCriteriaEdit has the server try pending edit id again.
func (c *Client) RetryCriteriaEdit(ctx context.Context, id int64, by string) (CriteriaEditResult, error) {
	return c.criteriaEdit(ctx, id, "retry", by)
}

func (c *Client) criteriaEdit(ctx context.Context, id int64, verb, by string) (CriteriaEditResult, error) {
	var res CriteriaEditResult
	return res, c.do(ctx, http.MethodPost, fmt.Sprintf("/criteria-edits/%d/%s", id, verb), nil, CriteriaEditOptions{By: by}, &res)
}
