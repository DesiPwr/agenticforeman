package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// PersonDecision is a decision the architect or the DB agent put to a
// person: the question, the tickets it affects and those held for it, the
// options (numbered from 1) and the one recommended with its reason. Once
// answered, Answer is the chosen option and AnsweredBy and AnsweredAt who
// chose it and when. TrackerKey is its question ticket, once filed, or the
// ticket already asking it that intake review named.
// Applied is what afm did with the answer so far, oldest first, and
// AppliedAt when it finished.
type PersonDecision struct {
	ID          int64     `json:"id"`
	RunID       int64     `json:"run_id"`
	Asker       string    `json:"asker"`
	Kind        string    `json:"kind"` // product, ticket-request or operator
	Question    string    `json:"question"`
	Tickets     []string  `json:"tickets"`
	Hold        []string  `json:"hold"`
	Options     []string  `json:"options"`
	Recommended int       `json:"recommended"`
	Reason      string    `json:"reason"`
	State       string    `json:"state"` // open or answered
	Answer      int       `json:"answer,omitempty"`
	Note        string    `json:"note,omitempty"`
	AnsweredBy  string    `json:"answered_by,omitempty"`
	AnsweredAt  time.Time `json:"answered_at,omitzero"`
	TrackerKey  string    `json:"tracker_key,omitempty"`
	TrackerURL  string    `json:"tracker_url,omitempty"`
	// TrackerAnswer is an answer given on the tracker ticket that names
	// none of the options, and TrackerAnswerBy who gave it: afm does not
	// guess, so a person picks the option it means.
	TrackerAnswer   string `json:"tracker_answer,omitempty"`
	TrackerAnswerBy string `json:"tracker_answer_by,omitempty"`
	// TrackerAttempts are afm's failed tries to file its question ticket;
	// TrackerError is the last one's error while it has none, or a note
	// on the ticket kept, such as that it read back otherwise.
	TrackerAttempts int    `json:"tracker_attempts,omitempty"`
	TrackerError    string `json:"tracker_error,omitempty"`
	// ApplyError is why applying the last answer's tracker changes failed,
	// which reopened the decision.
	ApplyError string        `json:"apply_error,omitempty"`
	Filed      time.Time     `json:"filed"`
	Applied    []AppliedStep `json:"applied"`
	AppliedAt  time.Time     `json:"applied_at,omitzero"`
	// AppliedBy is the person who marked the answer applied by hand
	// (POST /decisions/{id}/applied), with AppliedNote; empty when afm
	// applied it.
	AppliedBy   string `json:"applied_by,omitempty"`
	AppliedNote string `json:"applied_note,omitempty"`
	// Applies, on the answer's response only, says which run applies the
	// answer: the run that raised it, or, once that ended, how to continue
	// it. For an
	// intake's question it says whether drafting may start.
	Applies string `json:"applies,omitempty"`
	// NotApplied says, of an answer not yet applied whose run has ended
	// and that no running run applies, that it is not applied and the
	// command that applies it; empty otherwise.
	NotApplied string `json:"not_applied,omitempty"`
	// CanAsk is true while a person can ask the open decision in the
	// pack's tracker (POST /decisions/{id}/ask): it has no question ticket
	// yet and the tracker can file one. Asked, on the ask's response only,
	// says where it is asked.
	CanAsk bool   `json:"can_ask,omitempty"`
	Asked  string `json:"asked,omitempty"`
	// An intake review's question has no run (RunID 0): IntakeID is its
	// intake, Tickets its epic, Clauses the clauses it is about and Owner
	// who answers it.
	IntakeID int64    `json:"intake_id,omitempty"`
	Clauses  []string `json:"clauses,omitempty"`
	Owner    string   `json:"owner,omitempty"`
	// Title is the asker's one-line question, a question ticket's title;
	// NeedsTitle is set while it has none, its question being too long to
	// be one, so asking it in the tracker needs one written.
	Title      string `json:"title,omitempty"`
	NeedsTitle bool   `json:"needs_title,omitempty"`
	// Requirement names the requirement the decision would change, such as
	// "Billing PRD 1.3, clause 4.2", and OnlyProductOwner that only the
	// product owner can decide it, which files it in the tracker.
	Requirement      string `json:"requirement,omitempty"`
	OnlyProductOwner bool   `json:"only_product_owner,omitempty"`
	// InTrackerBecause says why its question ticket was filed: asked (a
	// person asked), product-owner (only the product owner can decide it),
	// kind (the pack files its kind) or intake (the pack files intake
	// review's questions). Empty while it has none, or for a ticket intake
	// review found already asking it.
	InTrackerBecause string `json:"in_tracker_because,omitempty"`
}

// AppliedStep is one thing afm did to a ticket with a person's answer:
// Step is criteria, sent_back, kept, contract, lease or resumed, and
// Detail says what in a sentence.
type AppliedStep struct {
	At     time.Time `json:"at"`
	RunID  int64     `json:"run_id"`
	Ticket string    `json:"ticket"`
	Step   string    `json:"step"`
	Detail string    `json:"detail"`
}

// AnswerOptions is a person's answer: the option, by its number or its
// text, a note, and who answers.
type AnswerOptions struct {
	Option string `json:"option"`
	Note   string `json:"note,omitempty"`
	By     string `json:"by,omitempty"`
}

// withLists is d with its lists [] rather than null, so a client can
// read each without a check.
func withLists(d PersonDecision) PersonDecision {
	d.Tickets, d.Hold, d.Options, d.Applied = orEmpty(d.Tickets), orEmpty(d.Hold), orEmpty(d.Options), orEmpty(d.Applied)
	return d
}

func allWithLists(ds []PersonDecision) []PersonDecision {
	for i := range ds {
		ds[i] = withLists(ds[i])
	}
	return orEmpty(ds)
}

func (s *Server) openDecisions(w http.ResponseWriter, r *http.Request) {
	ds, err := s.b.OpenDecisions(r.Context())
	s.answer(w, allWithLists(ds), err)
}

func (s *Server) ticketDecisions(w http.ResponseWriter, r *http.Request) {
	ds, err := s.b.TicketDecisions(r.Context(), r.PathValue("key"))
	s.answer(w, allWithLists(ds), err)
}

func (s *Server) decision(w http.ResponseWriter, r *http.Request) {
	id, ok := decisionID(w, r)
	if !ok {
		return
	}
	d, err := s.b.Decision(r.Context(), id)
	s.answer(w, withLists(d), err)
}

// decisionID is the decision the path names, or false once a 400 says
// it names none.
func decisionID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: fmt.Sprintf("decision %q is not an id", r.PathValue("id"))})
		return 0, false
	}
	return id, true
}

func (s *Server) answerDecision(w http.ResponseWriter, r *http.Request) {
	id, ok := decisionID(w, r)
	if !ok {
		return
	}
	var o AnswerOptions
	if !decode(w, r, &o) {
		return
	}
	if strings.TrimSpace(o.Option) == "" {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "an option is required"})
		return
	}
	o.By = who(r, o.By)
	d, err := s.b.AnswerDecision(r.Context(), id, o)
	s.answer(w, withLists(d), err)
}

func (s *Server) askDecision(w http.ResponseWriter, r *http.Request) {
	id, ok := decisionID(w, r)
	if !ok {
		return
	}
	var o AskOptions
	if !decode(w, r, &o) {
		return
	}
	o.Title = strings.TrimSpace(o.Title)
	d, err := s.b.AskDecision(r.Context(), id, o)
	s.answer(w, withLists(d), err)
}

// AskOptions is what asking a decision in the tracker may carry: Title, the
// one-line question to title its ticket with, for a decision whose asker
// wrote none. Empty keeps the asker's.
type AskOptions struct {
	Title string `json:"title,omitempty"`
}

// AskDecision files decision id as a question ticket in the pack's
// tracker. One already asked there is named, not filed again.
func (c *Client) AskDecision(ctx context.Context, id int64, o AskOptions) (PersonDecision, error) {
	var d PersonDecision
	return d, c.do(ctx, http.MethodPost, fmt.Sprintf("/decisions/%d/ask", id), nil, o, &d)
}

func (s *Server) markDecisionApplied(w http.ResponseWriter, r *http.Request) {
	id, ok := decisionID(w, r)
	if !ok {
		return
	}
	var o AppliedOptions
	if !decode(w, r, &o) {
		return
	}
	o.Note, o.By = strings.TrimSpace(o.Note), who(r, o.By)
	d, err := s.b.MarkDecisionApplied(r.Context(), id, o)
	s.answer(w, withLists(d), err)
}

// AppliedOptions marks an answered decision applied by hand: By, who
// carried out the answer, and Note, how, which may be empty.
type AppliedOptions struct {
	Note string `json:"note,omitempty"`
	By   string `json:"by,omitempty"`
}

// MarkDecisionApplied marks answered decision id applied by hand, so afm
// never applies it.
func (c *Client) MarkDecisionApplied(ctx context.Context, id int64, o AppliedOptions) (PersonDecision, error) {
	var d PersonDecision
	return d, c.do(ctx, http.MethodPost, fmt.Sprintf("/decisions/%d/applied", id), nil, o, &d)
}

// Decision reads one decision, open or answered, with what afm did with
// its answer so far.
func (c *Client) Decision(ctx context.Context, id int64) (PersonDecision, error) {
	var d PersonDecision
	return d, c.do(ctx, http.MethodGet, fmt.Sprintf("/decisions/%d", id), nil, nil, &d)
}

// TicketDecisions lists every decision that affects a ticket, newest
// first.
func (c *Client) TicketDecisions(ctx context.Context, key string) ([]PersonDecision, error) {
	var ds []PersonDecision
	return ds, c.do(ctx, http.MethodGet, "/tickets/"+url.PathEscape(key)+"/decisions", nil, nil, &ds)
}

// OpenDecisions lists every run's open decisions for a person, oldest first.
func (c *Client) OpenDecisions(ctx context.Context) ([]PersonDecision, error) {
	var ds []PersonDecision
	return ds, c.do(ctx, http.MethodGet, "/decisions/open", nil, nil, &ds)
}

// AnswerDecision answers decision id. A decision already answered is
// refused.
func (c *Client) AnswerDecision(ctx context.Context, id int64, o AnswerOptions) (PersonDecision, error) {
	var d PersonDecision
	return d, c.do(ctx, http.MethodPost, fmt.Sprintf("/decisions/%d/answer", id), nil, o, &d)
}
