package api

import (
	"context"
	"fmt"
	"net/http"
)

// FiguresWindow is how many hours worker machines' figures are kept at
// full detail before they are thinned to one an hour, the most
// it may be, and how many days they are kept at all.
type FiguresWindow struct {
	Hours    int `json:"hours"`
	MaxHours int `json:"max_hours"`
	KeptDays int `json:"kept_days"`
}

// FiguresWindowRequest sets the window, as who.
type FiguresWindowRequest struct {
	Hours int    `json:"hours"`
	By    string `json:"by,omitempty"`
}

// FiguresWindowBackend is a Backend that keeps worker machines' figures
// and the setting of how long they stay at full detail. A window outside
// its bounds is refused with ErrInvalid.
type FiguresWindowBackend interface {
	FiguresWindow(ctx context.Context) (FiguresWindow, error)
	SetFiguresWindow(ctx context.Context, hours int, by string) (FiguresWindow, error)
}

func (s *Server) figuresWindowRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /workers/figures-window", s.figuresWindow)
	mux.HandleFunc("PUT /workers/figures-window", s.setFiguresWindow)
}

func (s *Server) windowBackend() (FiguresWindowBackend, error) {
	b, ok := s.b.(FiguresWindowBackend)
	if !ok {
		return nil, fmt.Errorf("this server keeps no worker machines: %w", ErrNotFound)
	}
	return b, nil
}

func (s *Server) figuresWindow(w http.ResponseWriter, r *http.Request) {
	b, err := s.windowBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	v, err := b.FiguresWindow(r.Context())
	s.answer(w, v, err)
}

func (s *Server) setFiguresWindow(w http.ResponseWriter, r *http.Request) {
	b, err := s.windowBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	var req FiguresWindowRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	v, err := b.SetFiguresWindow(r.Context(), req.Hours, who(r, req.By))
	s.answer(w, v, err)
}

// FiguresWindow reads GET /workers/figures-window.
func (c *Client) FiguresWindow(ctx context.Context) (FiguresWindow, error) {
	var v FiguresWindow
	return v, c.do(ctx, http.MethodGet, "/workers/figures-window", nil, nil, &v)
}

// SetFiguresWindow sets how many hours worker figures stay at full detail.
func (c *Client) SetFiguresWindow(ctx context.Context, hours int, by string) (FiguresWindow, error) {
	var v FiguresWindow
	return v, c.do(ctx, http.MethodPut, "/workers/figures-window", nil, FiguresWindowRequest{Hours: hours, By: by}, &v)
}
