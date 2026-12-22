package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// DraftBackend takes an intake's drafts through a person's approval to the
// tracker. An unknown intake or draft wraps ErrNotFound. Deciding on a
// draft already in the tracker, or creating while a draft still waits for
// a person, wraps ErrConflict; an edit with no title or criteria wraps
// ErrInvalid. Once no draft waits, the approved ones are created: by
// ApproveIntake, by the last DecideDraft, or by CreateIntakeTickets after
// a failed try.
type DraftBackend interface {
	DecideDraft(ctx context.Context, id int64, draft string, d DraftDecision) (Draft, error)
	ApproveIntake(ctx context.Context, id int64, o CreateOptions) (CreateResult, error)
	CreateIntakeTickets(ctx context.Context, id int64, o CreateOptions) (CreateResult, error)
}

func (s *Server) draftRoutes(mux *http.ServeMux) {
	mux.HandleFunc("PUT /intake/{id}/drafts/{draft}", s.decideDraft(DraftEdit))
	mux.HandleFunc("POST /intake/{id}/drafts/{draft}/approve", s.decideDraft(DraftApprove))
	mux.HandleFunc("POST /intake/{id}/drafts/{draft}/drop", s.decideDraft(DraftDrop))
	mux.HandleFunc("POST /intake/{id}/approve", s.createCall(s.b.ApproveIntake))
	mux.HandleFunc("POST /intake/{id}/create", s.createCall(s.b.CreateIntakeTickets))
}

// Draft states, as package drafts names them: waiting for a person,
// approved, dropped, created, or held, created but read back without its
// criteria or clause ids.
const (
	DraftWaiting  = "draft"
	DraftApproved = "approved"
	DraftDropped  = "dropped"
	DraftCreated  = "created"
	DraftHeld     = "held"
)

// Draft actions a person takes.
const (
	DraftApprove = "approve"
	DraftDrop    = "drop"
	DraftEdit    = "edit"
)

// DraftDecision is a person's word on one draft: approve it, drop it, or
// edit its title and criteria, which sends it back for approval. An edit's
// Description, when given, replaces the draft's, "" clearing it; when left
// out the draft keeps its own.
type DraftDecision struct {
	Action      string   `json:"-"`
	Title       string   `json:"title,omitempty"`
	Criteria    []string `json:"criteria,omitempty"`
	Description *string  `json:"description,omitempty"`
	// NotDependsOn are drafts an edit removes from those the draft depends
	// on, such as one dropped since; the rest stay.
	NotDependsOn []string `json:"not_depends_on,omitempty"`
	By           string   `json:"by,omitempty"`
}

// CreateOptions is who approves or creates; the tracker team to create the
// tickets in, empty for the pack's; and the pack, a directory, empty for
// the server's.
type CreateOptions struct {
	By   string `json:"by,omitempty"`
	Team string `json:"team,omitempty"`
	Pack string `json:"pack,omitempty"`
}

// CreateResult is an intake's drafts after creation: every draft as it now
// is, the keys created, the tickets held for a person, and the command
// that plans the epic. Unassigned says, for any ticket of a new version
// this creation could not give to the epic's assignee, why.
type CreateResult struct {
	Epic       string   `json:"epic"`
	Drafts     []Draft  `json:"drafts"`
	Created    []string `json:"created"`
	Held       []Draft  `json:"held"`
	Plan       string   `json:"plan"`
	Unassigned []string `json:"unassigned,omitempty"`
}

// WithLists is d with every list [] rather than nil.
func (d Draft) WithLists() Draft {
	d.Criteria = nonNil(d.Criteria)
	d.DependsOn = nonNil(d.DependsOn)
	d.Clauses = nonNil(d.Clauses)
	if d.DependsOnReasons == nil {
		d.DependsOnReasons = map[string]string{}
	}
	return d
}

func withResultLists(r CreateResult) CreateResult {
	r.Drafts = draftLists(r.Drafts)
	r.Held = draftLists(r.Held)
	r.Created = nonNil(r.Created)
	return r
}

func draftLists(ds []Draft) []Draft {
	out := make([]Draft, len(ds))
	for i, d := range ds {
		out[i] = d.WithLists()
	}
	return out
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// decideDraft answers approve, drop and edit, each with the action the
// route names.
func (s *Server) decideDraft(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r, "intake")
		if !ok {
			return
		}
		var d DraftDecision
		if !decode(w, r, &d) {
			return
		}
		d.Action, d.By = action, who(r, d.By)
		if action == DraftEdit && strings.TrimSpace(d.Title) == "" {
			writeJSON(w, http.StatusBadRequest, errorResponse{Error: "an edit needs a title"})
			return
		}
		got, err := s.b.DecideDraft(r.Context(), id, r.PathValue("draft"), d)
		s.answer(w, got.WithLists(), err)
	}
}

// createCall answers approve and create, which differ only in the backend
// call they make.
func (s *Server) createCall(call func(ctx context.Context, id int64, o CreateOptions) (CreateResult, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r, "intake")
		if !ok {
			return
		}
		var o CreateOptions
		if !decode(w, r, &o) {
			return
		}
		o.By = who(r, o.By)
		res, err := call(r.Context(), id, o)
		s.answer(w, withResultLists(res), err)
	}
}

func draftPath(id int64, draft string) string {
	return fmt.Sprintf("/intake/%d/drafts/%s", id, url.PathEscape(draft))
}

// DecideDraft approves, drops or edits one draft.
func (c *Client) DecideDraft(ctx context.Context, id int64, draft string, d DraftDecision) (Draft, error) {
	method, path := http.MethodPost, draftPath(id, draft)
	switch d.Action {
	case DraftApprove, DraftDrop:
		path += "/" + d.Action
	case DraftEdit:
		method = http.MethodPut
	default:
		return Draft{}, fmt.Errorf("draft %s: unknown action %q", draft, d.Action)
	}
	var out Draft
	return out, c.do(ctx, method, path, nil, d, &out)
}

// ApproveIntake approves every draft still waiting, then creates the
// approved ones in the tracker.
func (c *Client) ApproveIntake(ctx context.Context, id int64, o CreateOptions) (CreateResult, error) {
	var out CreateResult
	return out, c.do(ctx, http.MethodPost, fmt.Sprintf("/intake/%d/approve", id), nil, o, &out)
}

// CreateIntakeTickets creates the approved drafts not yet in the tracker,
// as after a failed try.
func (c *Client) CreateIntakeTickets(ctx context.Context, id int64, o CreateOptions) (CreateResult, error) {
	var out CreateResult
	return out, c.do(ctx, http.MethodPost, fmt.Sprintf("/intake/%d/create", id), nil, o, &out)
}
