package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// WorkerLinks are the links between the conductor and its worker
// machines: the server's ServerConfig.WorkerLinks.
type WorkerLinks interface {
	Links(ctx context.Context) (WorkerLinkList, error)
	Link(ctx context.Context, name string) (link.Link, error)
}

// WorkerLinkList is GET /workers/links: whether the conductor listens for
// workers, at which addresses and with which key, what its firewall check
// found ("" when nothing blocks workers), the versions it runs, and each
// machine's link.
type WorkerLinkList struct {
	Listening   bool          `json:"listening"`
	Addresses   []string      `json:"addresses"`
	Fingerprint string        `json:"fingerprint"`
	Firewall    string        `json:"firewall"`
	Conductor   link.Versions `json:"conductor"`
	Machines    []link.Link   `json:"machines"`
}

// linkRoute is the worker route the links part builds.
const linkRoute = "/workers/{name}/link"

// builtWorkerRoute is the handler of a worker route that is built on this
// server, nil for one that still answers that it is not.
func (s *Server) builtWorkerRoute(r WorkerRoute) http.HandlerFunc {
	if r.Path == linkRoute && s.cfg.WorkerLinks != nil {
		return s.workerLink
	}
	return s.presenceRoute(r)
}

// workerLinks lists every machine's link and the conductor's own.
func (s *Server) workerLinks(w http.ResponseWriter, r *http.Request) {
	if s.cfg.WorkerLinks == nil {
		writeJSON(w, http.StatusOK, WorkerLinkList{Addresses: []string{}, Machines: []link.Link{}})
		return
	}
	l, err := s.cfg.WorkerLinks.Links(r.Context())
	s.answer(w, l, err)
}

// workerLink is one machine's addresses, route and why, and versions.
func (s *Server) workerLink(w http.ResponseWriter, r *http.Request) {
	l, err := s.cfg.WorkerLinks.Link(r.Context(), r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, errorResponse{Error: err.Error()})
		return
	}
	s.answer(w, l, err)
}
