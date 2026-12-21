package api

import "net/http"

// decisions lists a run's architect decisions, newest first, for the
// Decisions page. Every list is [] when empty.
func (s *Server) decisions(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.PathValue("run"), func(run RunRef) {
		ds, err := s.b.Decisions(r.Context(), run)
		for i := range ds {
			ds[i].Tickets = orEmpty(ds[i].Tickets)
		}
		s.answer(w, ds, err)
	})
}
