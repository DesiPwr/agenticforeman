package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// AskerTicketRequest asks the decisions a builder's ticket_request files.
// afm applies their answers in conductor code; the architect only reads a
// person's note on one into the edits afm then makes.
const AskerTicketRequest = "ticket-request"

// EventRequestFiled keeps a ticket request's own fields, about the ticket
// that asked, so its decision can be applied as asked. Its body is a
// Request.
const EventRequestFiled = "ticket_request_filed"

// The options of a ticket request's decision, by number.
const (
	RequestApply  = 1
	RequestReject = 2
	RequestAsk    = 3
)

// Request is a builder's ticket request: a new ticket, or a criterion of
// Ticket moved to MoveTo, or split off into a new ticket when MoveTo is
// empty. ProposedBy names who proposed it, such as qa or architect.
type Request struct {
	Decision    int64  `json:"decision_id"`
	Ticket      string `json:"ticket"`
	Summary     string `json:"summary"`
	Description string `json:"description,omitempty"`
	Criterion   string `json:"criterion,omitempty"`
	// Clauses are the requirement clauses the criterion carries that no
	// other criterion of its ticket does: they move with it.
	Clauses    []string `json:"clauses,omitempty"`
	Criteria   []string `json:"criteria,omitempty"`
	MoveTo     []string `json:"move_to,omitempty"`
	Blocks     []string `json:"blocks,omitempty"`
	BlockedBy  []string `json:"blocked_by,omitempty"`
	ProposedBy string   `json:"proposed_by,omitempty"`
	// Repo is the repo the new ticket is built in, owner/name or name,
	// when the builder names one: a follow-up for a repo its run does not
	// hold stays out of that run.
	Repo string `json:"repo,omitempty"`
	// Order is which way a criterion split off into a new ticket runs
	// relative to its source: OrderBefore, OrderAfter or OrderNeither;
	// "" says nothing, which links them as related.
	Order string `json:"order,omitempty"`
	// PersonStep marks the new ticket as a person's step with no code to
	// build, such as running a command against staging: afm files it but
	// never builds it.
	PersonStep bool `json:"person_step,omitempty"`
}

// Which way a split criterion's new ticket runs relative to its source.
const (
	// OrderBefore: the new ticket merges first and blocks its source.
	OrderBefore = "before"
	// OrderAfter: the new ticket can start only once its source merges, so
	// the source blocks it.
	OrderAfter = "after"
	// OrderNeither: no order between them; they are linked as related.
	OrderNeither = "neither"
)

// orders are the Order values a request may give.
var orders = []string{"", OrderBefore, OrderAfter, OrderNeither}

// What says what the request asks, in words.
func (r Request) What() string {
	switch {
	case r.Criterion != "" && len(r.MoveTo) > 0:
		return fmt.Sprintf("move the criterion %q%s from %s to %s", r.Criterion, r.withClauses(), r.Ticket, strings.Join(r.moveNames(), ", "))
	case r.Criterion != "":
		return fmt.Sprintf("split the criterion %q%s off %s into a new ticket, %q", r.Criterion, r.withClauses(), r.Ticket, r.Summary)
	}
	return fmt.Sprintf("file a new ticket, %q", r.Summary)
}

// withClauses names the clauses moving with the criterion, "" for none.
func (r Request) withClauses() string {
	if len(r.Clauses) == 0 {
		return ""
	}
	return " with its requirement clauses " + strings.Join(r.Clauses, ", ")
}

// AllCriteria are the criteria the ticket the request files carries: those
// under an Acceptance criteria heading in its description, those it lists,
// and the criterion it splits off, each once.
func (r Request) AllCriteria() []string {
	var out []string
	for _, c := range slices.Concat(tracker.CriteriaItems(r.Description), r.Criteria, []string{r.Criterion}) {
		if c = strings.Join(strings.Fields(c), " "); c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// ErrNoCriteria refuses a request for a new ticket that states no
// criteria: afm's join holds a ticket with none, so a person would have
// to write them before it could build.
var ErrNoCriteria = errors.New("a request for a new ticket needs its acceptance criteria: list them in criteria, one per item")

// CheckRequest refuses a request afm could not apply as asked, before it
// is offered to a person as a decision.
func CheckRequest(r Request) error {
	switch {
	case strings.TrimSpace(r.Summary) == "":
		return errors.New("a ticket request needs a summary")
	case r.Criterion != "" && r.Ticket == "":
		return errors.New("a request to move a criterion needs the ticket it moves from")
	case len(r.AllCriteria()) == 0:
		return ErrNoCriteria
	case !slices.Contains(orders, r.Order):
		return fmt.Errorf("order %q is not one afm knows: give %s, %s or %s, or leave it empty", r.Order, OrderBefore, OrderAfter, OrderNeither)
	}
	return nil
}

// byReviewers reports whether QA or the architect proposed the request,
// which makes applying it the recommendation.
func (r Request) byReviewers() bool {
	p := strings.ToLower(r.ProposedBy)
	return strings.Contains(p, "qa") || strings.Contains(p, "architect")
}

// FileRequest puts a builder's ticket request to a person at once, as a
// decision: apply it in the tracker, reject it, or ask in the tracker. A
// request that moves a criterion holds its ticket, which waits on the answer
// rather than failing on that criterion.
func FileRequest(ctx context.Context, st Store, runID int64, r Request) (store.PersonDecision, error) {
	if err := CheckRequest(r); err != nil {
		return store.PersonDecision{}, err
	}
	d, err := File(ctx, st, requestDecision(runID, r))
	if err != nil {
		return store.PersonDecision{}, err
	}
	r.Decision = d.ID
	body, err := json.Marshal(r)
	if err != nil {
		return d, fmt.Errorf("encode ticket request: %w", err)
	}
	_, err = st.AppendEvent(ctx, store.Event{RunID: runID, Kind: EventRequestFiled, Subject: r.Ticket, Body: string(body)})
	return d, err //nolint:wrapcheck // store errors say what failed
}

func requestDecision(runID int64, r Request) store.PersonDecision {
	// A pending request's decision number is no ticket: only keys go in.
	var tickets []string
	for _, k := range slices.Concat([]string{r.Ticket}, r.MoveKeys(), r.Blocks) {
		if k != "" && !slices.Contains(tickets, k) {
			tickets = append(tickets, k)
		}
	}
	var hold []string
	reject := "Reject it: no ticket is filed"
	ask := fmt.Sprintf("Ask in the tracker: afm leaves the request on %s for its owner", strings.Join(tickets, ", "))
	if r.Criterion != "" {
		hold = []string{r.Ticket}
		reject = fmt.Sprintf("Reject it: %s keeps the criterion and builds it", r.Ticket)
		ask += fmt.Sprintf(", and holds %s for a person", r.Ticket)
	}
	recommended, why := RequestAsk, "only the builder proposes it, so the tickets' owner should weigh it"
	if r.byReviewers() {
		recommended, why = RequestApply, r.ProposedBy+" proposed it"
		if strings.EqualFold(r.ProposedBy, "qa") {
			why = "QA proposed it"
		}
	}
	reason := fmt.Sprintf("%s. The request: %s.", why, r.Summary)
	if r.Description != "" {
		reason += " " + r.Description
	}
	if r.Criterion == "" && len(r.Criteria) > 0 {
		reason += " Its criteria: " + strings.Join(r.Criteria, "; ") + "."
	}
	return store.PersonDecision{
		RunID: runID, Asker: AskerTicketRequest, Kind: store.PersonDecisionTicketRequest,
		Question: fmt.Sprintf("Apply %s's ticket request to %s?", r.Ticket, r.What()),
		Tickets:  tickets, Hold: hold,
		Options:     []string{"Apply it in the tracker: " + r.What(), reject, ask},
		Recommended: recommended, Reason: reason,
	}
}

// RequestStore is what reading a ticket request back needs. *store.Store
// is one.
type RequestStore interface {
	DecisionEvents(ctx context.Context, kind string, id int64) ([]store.Event, error)
}

// RequestOf is the ticket request decision id was filed for. A decision no
// ticket request filed is an error.
func RequestOf(ctx context.Context, st RequestStore, id int64) (Request, error) {
	evs, err := st.DecisionEvents(ctx, EventRequestFiled, id)
	if err != nil {
		return Request{}, err //nolint:wrapcheck // store errors say what failed
	}
	if len(evs) == 0 {
		return Request{}, fmt.Errorf("decision %d: no ticket request: %w", id, store.ErrNotFound)
	}
	var r Request
	if err := json.Unmarshal([]byte(evs[len(evs)-1].Body), &r); err != nil {
		return Request{}, fmt.Errorf("decision %d: read its ticket request: %w", id, err)
	}
	return r, nil
}

// EventApplied records a step of applying a decision; the scheduler writes
// it. Its body names the decision as decision_id, the step, and for the
// StepFiled step the ticket it filed.
const EventApplied = "decision_applied"

// StepFiled is the step of applying a ticket request that filed its ticket.
const StepFiled = "filed"

// FiledTicket is the key of the ticket applying request id filed, "" when
// none is filed yet.
func FiledTicket(ctx context.Context, st RequestStore, id int64) (string, error) {
	evs, err := st.DecisionEvents(ctx, EventApplied, id)
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	for _, e := range evs {
		var b struct {
			Step  string `json:"step"`
			Filed string `json:"filed"`
		}
		if json.Unmarshal([]byte(e.Body), &b) == nil && b.Step == StepFiled && b.Filed != "" {
			return b.Filed, nil
		}
	}
	return "", nil
}

// WithFiledKeys is r with each decision number it moves criteria to, as a
// builder names a ticket an earlier request of the run asked for, replaced
// by the key of the ticket that request filed, once one is filed
// . A number not filed yet, or not read, stays as given.
func (r Request) WithFiledKeys(ctx context.Context, st RequestStore) Request {
	moveTo := slices.Clone(r.MoveTo)
	for i, k := range moveTo {
		id, err := strconv.ParseInt(k, 10, 64)
		if err != nil {
			continue
		}
		if key, err := FiledTicket(ctx, st, id); err == nil && key != "" {
			moveTo[i] = key
		}
	}
	r.MoveTo = moveTo
	return r
}
