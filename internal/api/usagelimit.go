package api

import (
	"context"
	"fmt"
	"net/http"
)

// UsageLimit is the server's plan usage limit, 0 to 1: the plan
// usage at which a machine takes no new ticket or turn. Placement and every
// run read it, so a change holds from the next placement on. Default is
// the limit until one is set.
type UsageLimit struct {
	Limit   float64 `json:"limit"`
	Default float64 `json:"default"`
}

// UsageLimitRequest sets the limit, as who.
type UsageLimitRequest struct {
	Limit float64 `json:"limit"`
	By    string  `json:"by,omitempty"`
}

// UsageLimitBackend is a Backend that keeps the plan usage limit. A limit
// not above 0 and at most 1 is refused with ErrInvalid.
type UsageLimitBackend interface {
	UsageLimit(ctx context.Context) (UsageLimit, error)
	SetUsageLimit(ctx context.Context, limit float64, by string) (UsageLimit, error)
}

func (s *Server) usageLimitRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /usage-limit", s.usageLimit)
	mux.HandleFunc("PUT /usage-limit", s.setUsageLimit)
}

func (s *Server) limitBackend() (UsageLimitBackend, error) {
	b, ok := s.b.(UsageLimitBackend)
	if !ok {
		return nil, fmt.Errorf("this server keeps no plan usage limit: %w", ErrNotFound)
	}
	return b, nil
}

func (s *Server) usageLimit(w http.ResponseWriter, r *http.Request) {
	b, err := s.limitBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	v, err := b.UsageLimit(r.Context())
	s.answer(w, v, err)
}

func (s *Server) setUsageLimit(w http.ResponseWriter, r *http.Request) {
	b, err := s.limitBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	var req UsageLimitRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	v, err := b.SetUsageLimit(r.Context(), req.Limit, who(r, req.By))
	s.answer(w, v, err)
}

// UsageLimit reads GET /usage-limit.
func (c *Client) UsageLimit(ctx context.Context) (UsageLimit, error) {
	var v UsageLimit
	return v, c.do(ctx, http.MethodGet, "/usage-limit", nil, nil, &v)
}

// SetUsageLimit sets the plan usage limit, 0 to 1.
func (c *Client) SetUsageLimit(ctx context.Context, limit float64, by string) (UsageLimit, error) {
	var v UsageLimit
	return v, c.do(ctx, http.MethodPut, "/usage-limit", nil, UsageLimitRequest{Limit: limit, By: by}, &v)
}
