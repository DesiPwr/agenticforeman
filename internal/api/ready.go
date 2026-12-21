package api

import (
	"context"
	"fmt"
	"net/http"
)

// ReadyList is a kept project's tickets in the tracker's ready status, as
// the New run form offers them to pick: ready to build, waiting on
// blockers, and held for a person. Project is the tracker project listed.
// Every list is [] when empty.
type ReadyList struct {
	Project string        `json:"project"`
	Ready   []ReadyTicket `json:"ready"`
	Blocked []ReadyTicket `json:"blocked"`
	Held    []ReadyTicket `json:"held"`
}

// ReadyTicket is one ticket of a ReadyList. BlockedBy names its unfinished
// blockers; Reason is why a held one is held.
type ReadyTicket struct {
	Key       string   `json:"key"`
	Title     string   `json:"title,omitempty"`
	URL       string   `json:"url,omitempty"`
	BlockedBy []string `json:"blocked_by,omitempty"`
	Reason    string   `json:"reason,omitempty"`
}

// ReadyLister is a Backend that can list a kept project's ready tickets:
// those of epic, or of the project's own tracker project when epic is
// empty. It is apart from Backend so that a server without a tracker
// still serves the rest.
type ReadyLister interface {
	ReadyTickets(ctx context.Context, name, epic string) (ReadyList, error)
}

func (s *Server) readyTickets(w http.ResponseWriter, r *http.Request) {
	rl, ok := s.b.(ReadyLister)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot list ready tickets: %w", ErrNotFound))
		return
	}
	list, err := rl.ReadyTickets(r.Context(), r.PathValue("name"), r.URL.Query().Get("epic"))
	list.Ready, list.Blocked, list.Held = orEmpty(list.Ready), orEmpty(list.Blocked), orEmpty(list.Held)
	s.answer(w, list, err)
}
