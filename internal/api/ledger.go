package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// IntakeDelta is what a delta found between the version compared with and
// the new one: how many clauses are unchanged (their ledger entries carried
// over), those changed, added and removed, the changes proposed for only
// those, and Report, what afm recommends for each. Taking a version in
// changes nothing in the tracker. From is the version compared with.
type IntakeDelta struct {
	From      string         `json:"from"`
	Unchanged int            `json:"unchanged"`
	Changed   []ClauseChange `json:"changed"`
	Added     []Clause       `json:"added"`
	Removed   []Clause       `json:"removed"`
	Proposals []Proposal     `json:"proposals"`
	Report    []ClauseReport `json:"report"`
}

// What a report recommends for a changed clause.
const (
	RecommendNoWork    = "no work"
	RecommendNewTicket = "new ticket"
)

// ClauseReport is one changed, added or removed clause for a person to
// decide on: its Old and New wording (Old is nil for an added clause, New
// for a removed one), the Tickets carrying it, and what afm recommends,
// RecommendNoWork or RecommendNewTicket, with Why.
type ClauseReport struct {
	Old            *Clause  `json:"old,omitempty"`
	New            *Clause  `json:"new,omitempty"`
	Tickets        []string `json:"tickets"`
	Recommendation string   `json:"recommendation"`
	Why            string   `json:"why"`
}

// ClauseChange is a clause in the old version and what it became.
type ClauseChange struct {
	Old Clause `json:"old"`
	New Clause `json:"new"`
}

// Proposal is a change a delta proposes for a person to approve: kind edit
// rewords a ticket's criterion, ticket asks for a new ticket, remove drops
// a criterion. Ticket is empty on a new ticket until it is approved.
// Reason says why one dismissed or superseded was closed unapplied.
type Proposal struct {
	ID        int64     `json:"id"`
	Intake    int64     `json:"intake"`
	Kind      string    `json:"kind"`
	Ticket    string    `json:"ticket,omitempty"`
	OldClause string    `json:"old_clause,omitempty"`
	NewClause string    `json:"new_clause,omitempty"`
	OldText   string    `json:"old_text,omitempty"`
	NewText   string    `json:"new_text,omitempty"`
	State     string    `json:"state"`
	Reason    string    `json:"reason,omitempty"`
	DecidedBy string    `json:"decided_by,omitempty"`
	Decided   time.Time `json:"decided,omitzero"`
	// Tracker is what approving did to the ticket in the tracker; only the
	// answer to an approval has it.
	Tracker *ProposalTracker `json:"tracker,omitempty"`
	// Carried is the clause the ticket carries after an approval, later than
	// NewClause when its statement held in later versions. Next is the
	// proposal asking it to take the change after that, 0 when none does.
	// Only the answer to an approval has them.
	Carried string `json:"carried,omitempty"`
	Next    int64  `json:"next,omitempty"`
}

// What approving a proposal did in the tracker: rewrote the ticket's
// criteria, created a follow-up ticket instead because its work is started
// or finished, created a ticket for a clause no ticket carries, only
// commented, or nothing.
const (
	TrackerUpdated   = "updated"
	TrackerFollowUp  = "follow_up"
	TrackerCreated   = "created"
	TrackerCommented = "commented"
	TrackerNone      = "none"
)

// ProposalTracker is what an approval did to its ticket: the Action, the
// ticket's Status as read, the follow-up draft's id, the key of the ticket
// Created, why that was left Unassigned, the criterion a removal proposes
// dropping, whether its builder was Told, and Problem when a write or its
// read-back failed, left for a person. Description, on an update, says
// whether the rest of the ticket's description, outside its criteria and
// requirements, was kept as the tracker had it or rewritten by the change
// itself.
type ProposalTracker struct {
	Action      string `json:"action"`
	Status      string `json:"status,omitempty"`
	FollowUp    string `json:"follow_up,omitempty"`
	Created     string `json:"created,omitempty"`
	Unassigned  string `json:"unassigned,omitempty"`
	Drop        string `json:"drop,omitempty"`
	Told        bool   `json:"told,omitempty"`
	Description string `json:"description,omitempty"`
	Problem     string `json:"problem,omitempty"`
}

// What an update did to the rest of a ticket's description.
const (
	DescriptionKept      = "kept"
	DescriptionRewritten = "rewritten"
)

// LedgerEntry is what carries a clause: a ticket (state carried), or
// nothing to build or deferred, each with a reason and no ticket. Remove,
// on a carried entry, takes the ticket off the clause's carriers instead.
type LedgerEntry struct {
	Clause string `json:"clause"`
	Ticket string `json:"ticket,omitempty"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	Remove bool   `json:"remove,omitempty"`
}

// ApproveRequest approves a proposal; Ticket names the ticket that carries
// a new clause, and is needed only for a proposal of a new ticket.
type ApproveRequest struct {
	Ticket string `json:"ticket,omitempty"`
	By     string `json:"by,omitempty"`
}

func (s *Server) setLedger(w http.ResponseWriter, r *http.Request) {
	var e LedgerEntry
	if !decode(w, r, &e) {
		return
	}
	s.answer(w, e, s.b.SetLedger(r.Context(), e))
}

func (s *Server) intakeProposals(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "intake")
	if !ok {
		return
	}
	ps, err := s.b.IntakeProposals(r.Context(), id)
	s.answer(w, ps, err)
}

func (s *Server) intakeDelta(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "intake")
	if !ok {
		return
	}
	d, err := s.b.IntakeDelta(r.Context(), id)
	s.answer(w, d, err)
}

func (s *Server) approveProposal(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "proposal")
	if !ok {
		return
	}
	var o ApproveRequest
	if !decode(w, r, &o) {
		return
	}
	o.By = who(r, o.By)
	p, err := s.b.ApproveProposal(r.Context(), id, o)
	s.answer(w, p, err)
}

// pathID is the path's positive id, or false once it has answered 400.
func pathID(w http.ResponseWriter, r *http.Request, what string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: fmt.Sprintf("%s %q is not an id", what, r.PathValue("id"))})
		return 0, false
	}
	return id, true
}

// SetLedger records what carries a clause.
func (c *Client) SetLedger(ctx context.Context, e LedgerEntry) error {
	return c.do(ctx, http.MethodPost, "/intake/ledger", nil, e, nil)
}

// IntakeDelta is what the delta that kept an intake found.
func (c *Client) IntakeDelta(ctx context.Context, id int64) (IntakeDelta, error) {
	var d IntakeDelta
	return d, c.do(ctx, http.MethodGet, fmt.Sprintf("/intake/%d/delta", id), nil, nil, &d)
}

// IntakeProposals lists the changes a delta proposed, in the order drafted.
func (c *Client) IntakeProposals(ctx context.Context, id int64) ([]Proposal, error) {
	var ps []Proposal
	return ps, c.do(ctx, http.MethodGet, fmt.Sprintf("/intake/%d/proposals", id), nil, nil, &ps)
}

// ApproveProposal approves a proposal, applying it to the ledger.
func (c *Client) ApproveProposal(ctx context.Context, id int64, o ApproveRequest) (Proposal, error) {
	var p Proposal
	return p, c.do(ctx, http.MethodPost, fmt.Sprintf("/intake/proposals/%d/approve", id), nil, o, &p)
}
