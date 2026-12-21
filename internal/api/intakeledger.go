package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/DesiPwr/agenticforeman/internal/intake"
)

// Draft is one ticket an intake drafted, kept in afm until it is created
// in the tracker. Size is S, M or L; DependsOn names other drafts by id, or
// tracker keys; Clauses are the clause ids it carries. State is one of the
// Draft states; Ticket and URL are set once it is created, and Problem says
// why a created ticket is held. CriteriaSource is set only for a ticket
// that existed before afm: where its criteria were found. Description is
// the rest of the ticket in Markdown, as drafting wrote it or a person
// edited it; DependsOnReasons says, for any of DependsOn, what it runs
// through.
type Draft struct {
	ID               string            `json:"id"`
	Summary          string            `json:"summary"`
	Kind             string            `json:"kind"`
	Repo             string            `json:"repo"`
	Size             string            `json:"size"`
	Description      string            `json:"description"`
	Criteria         []string          `json:"criteria"`
	DependsOn        []string          `json:"depends_on"`
	DependsOnReasons map[string]string `json:"depends_on_reasons"`
	Clauses          []string          `json:"clauses"`
	State            string            `json:"state"`
	Ticket           string            `json:"ticket,omitempty"`
	URL              string            `json:"url,omitempty"`
	Problem          string            `json:"problem,omitempty"`
	CriteriaSource   string            `json:"criteria_source,omitempty"`
}

// Where an existing ticket's criteria were found: under its Acceptance
// criteria heading, recovered from a list elsewhere in its description for
// a person to confirm, or nowhere, which holds it.
const (
	CriteriaFound     = "found"
	CriteriaRecovered = "recovered"
	CriteriaMissing   = "missing"
)

// LedgerRow is one clause and what carries it. Status is carried (by
// Drafts and Tickets, tracker keys), nothing or deferred (with Reason), or
// uncarried. Flags are drafts citing the clause whose criterion keeps
// behaviour unchanged where the clause changes it.
type LedgerRow struct {
	Clause  Clause        `json:"clause"`
	Status  string        `json:"status"`
	Drafts  []string      `json:"drafts,omitempty"`
	Tickets []string      `json:"tickets,omitempty"`
	Reason  string        `json:"reason,omitempty"`
	Flags   []intake.Flag `json:"flags,omitempty"`
}

// IntakeLedger is every clause of an intake in document order, with the
// clauses still uncarried, which hold the intake back, and those flagged.
type IntakeLedger struct {
	ID        int64       `json:"id"`
	Rows      []LedgerRow `json:"rows"`
	Uncarried []string    `json:"uncarried"`
	Flagged   []string    `json:"flagged"`
}

func (s *Server) intakeDrafts(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "intake")
	if !ok {
		return
	}
	ds, err := s.b.IntakeDrafts(r.Context(), id)
	s.answer(w, ds, err)
}

func (s *Server) intakeLedger(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "intake")
	if !ok {
		return
	}
	l, err := s.b.IntakeLedger(r.Context(), id)
	s.answer(w, l, err)
}

// IntakeDrafts lists an intake's drafts in the order drafted.
func (c *Client) IntakeDrafts(ctx context.Context, id int64) ([]Draft, error) {
	var ds []Draft
	return ds, c.do(ctx, http.MethodGet, fmt.Sprintf("/intake/%d/drafts", id), nil, nil, &ds)
}

// IntakeLedger reads an intake's clause ledger.
func (c *Client) IntakeLedger(ctx context.Context, id int64) (IntakeLedger, error) {
	var l IntakeLedger
	return l, c.do(ctx, http.MethodGet, fmt.Sprintf("/intake/%d/ledger", id), nil, nil, &l)
}
