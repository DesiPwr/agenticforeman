package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
)

func (s *Server) projects(w http.ResponseWriter, r *http.Request) {
	ps, err := s.b.Projects(r.Context())
	s.answer(w, ps, err)
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.answer(w, nil, fmt.Errorf("read request: %w: %w", err, ErrInvalid))
		return
	}
	var p Project
	if err := json.Unmarshal(body, &p); err != nil {
		s.answer(w, nil, fmt.Errorf("read request: %w: %w", err, ErrInvalid))
		return
	}
	if p, err = p.withDefaultRounds(body); err != nil {
		s.answer(w, nil, err)
		return
	}
	p, err = p.Prepare()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	p, err = s.b.CreateProject(r.Context(), p)
	s.answer(w, p, err)
}

func (s *Server) project(w http.ResponseWriter, r *http.Request) {
	p, err := s.b.Project(r.Context(), r.PathValue("name"))
	s.answer(w, p, err)
}

// deleteProject removes a kept project, as by, the query's by=, who is
// required.
func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	by := strings.TrimSpace(r.URL.Query().Get("by"))
	if by == "" {
		s.answer(w, nil, fieldErr("by", "who is removing the project is required"))
		return
	}
	name := r.PathValue("name")
	err := s.b.DeleteProject(r.Context(), name, by)
	s.answer(w, map[string]string{"removed": name}, err)
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	p, err := s.b.Project(r.Context(), r.PathValue("name"))
	s.answer(w, p.Options.Settings().InForce(runtime.GOOS), err)
}

func (s *Server) projectHistory(w http.ResponseWriter, r *http.Request) {
	h, err := s.b.ProjectHistory(r.Context(), r.PathValue("name"))
	if h == nil && err == nil {
		h = []ProjectChange{}
	}
	s.answer(w, h, err)
}

// setSettings changes only the settings the body names, so a caller sends
// what it changes and "by", who it is. The backend refuses the change when
// the project changed after it was read here, so two calls at once cannot
// lose either change.
func (s *Server) setSettings(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.answer(w, nil, fmt.Errorf("read request: %w: %w", err, ErrInvalid))
		return
	}
	name := r.PathValue("name")
	p, err := s.b.Project(r.Context(), name)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	set, by, err := applyUpdate(p.Options.Settings(), body)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	got, err := s.b.SetProjectSettings(r.Context(), name, set, by, p.Version)
	s.answer(w, got.InForce(runtime.GOOS), err)
}

func (s *Server) ticketAgents(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		as, err := s.b.TicketAgents(r.Context(), run, r.PathValue("key"))
		s.answer(w, as, err)
	})
}

func (s *Server) ticketTracker(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		t, err := s.b.TicketTracker(r.Context(), run, r.PathValue("key"))
		s.answer(w, t, err)
	})
}

func (s *Server) agentOutput(w http.ResponseWriter, r *http.Request) {
	p, err := ParsePage(r.URL.Query())
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	out, err := s.b.AgentOutput(r.Context(), r.PathValue("session"), p)
	s.answer(w, out, err)
}

func (s *Server) runLog(w http.ResponseWriter, r *http.Request) {
	p, err := ParsePage(r.URL.Query())
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	f, err := ParseLogFilter(r.URL.Query())
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	withRun(w, r.PathValue("run"), func(run RunRef) {
		lp, err := s.b.RunLog(r.Context(), run, p, f)
		s.answer(w, lp, err)
	})
}

// ParsePage reads after and limit from a query. No limit is
// DefaultPageLimit; more than MaxPageLimit is refused.
func ParsePage(q url.Values) (Page, error) {
	p := Page{Limit: DefaultPageLimit}
	if v := q.Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return Page{}, fieldErr("after", fmt.Sprintf("must be an ID of zero or more, not %q", v))
		}
		p.After = n
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxPageLimit {
			return Page{}, fieldErr("limit", fmt.Sprintf("must be from 1 to %d, not %q", MaxPageLimit, v))
		}
		p.Limit = n
	}
	return p, nil
}

func (p Page) query() url.Values {
	q := url.Values{}
	if p.After > 0 {
		q.Set("after", strconv.FormatInt(p.After, 10))
	}
	if p.Limit > 0 {
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	return q
}
