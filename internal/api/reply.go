package api

import (
	"net/http"
	"strings"
)

// reply answers POST /messages/{id}/reply: o's text goes to whoever wrote
// message id to the operator, and that message leaves the inbox.
func (s *Server) reply(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "message")
	if !ok {
		return
	}
	var req SayOptions
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Body) == "" {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "a reply's text is required"})
		return
	}
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		m, err := s.b.Reply(r.Context(), run, id, req)
		s.answer(w, m, err)
	})
}
