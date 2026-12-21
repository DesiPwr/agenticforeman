package hub

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

type sendArgs struct {
	To   string `json:"to"`
	Body string `json:"body"`
	Kind string `json:"kind"`
}

type sentMessage struct {
	ID   int64  `json:"id"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

func send(ctx context.Context, s *Server, a sendArgs) (any, error) {
	if err := need("to", a.To, "body", a.Body); err != nil {
		return nil, err
	}
	kind := cmp.Or(a.Kind, store.KindInfo)
	if !slices.Contains([]string{store.KindInfo, store.KindQuestion, store.KindBlocking}, kind) {
		return nil, fmt.Errorf("kind %q is not info, question or blocking", kind)
	}
	m, err := s.st.SendMessage(ctx, store.Message{RunID: s.id.RunID, From: s.id.Agent, To: a.To, Kind: kind, Body: a.Body})
	if err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	if err := s.recordQuestion(ctx, m); err != nil {
		return nil, err
	}
	return sentMessage{ID: m.ID, To: m.To, Kind: m.Kind}, nil
}

type inboxMessage struct {
	ID   int64     `json:"id"`
	From string    `json:"from"`
	To   string    `json:"to"`
	Kind string    `json:"kind"`
	Body string    `json:"body"`
	Sent time.Time `json:"sent"`
}

// inbox returns the messages sent to the agent and to its role, oldest first,
// and marks them read, except blocking ones: those stay until the agent
// acknowledges them with ack, because reading one is not acting on it. A
// message to a role is read by the first of its agents to look.
func inbox(ctx context.Context, s *Server, _ struct{}) (any, error) {
	all, err := s.mine(ctx, s.st.Inbox)
	if err != nil {
		return nil, err
	}
	out := make([]inboxMessage, 0, len(all))
	for _, m := range all {
		if m.Kind == store.KindBlocking {
			out = append(out, inboxMessage{ID: m.ID, From: m.From, To: m.To, Kind: m.Kind, Body: m.Body, Sent: m.CreatedAt})
			continue
		}
		if err := s.st.MarkRead(ctx, s.id.RunID, m.ID); err != nil {
			return nil, err //nolint:wrapcheck // dispatch adds the tool name
		}
		out = append(out, inboxMessage{ID: m.ID, From: m.From, To: m.To, Kind: m.Kind, Body: m.Body, Sent: m.CreatedAt})
	}
	return out, nil
}

type reportArgs struct {
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

func report(ctx context.Context, s *Server, a reportArgs) (any, error) {
	if err := need("status", a.Status, "summary", a.Summary); err != nil {
		return nil, err
	}
	if a.Status != "done" && a.Status != "blocked" {
		return nil, fmt.Errorf("status %q is not done or blocked", a.Status)
	}
	return s.request(ctx, EventReport, cmp.Or(s.id.Ticket, s.id.Agent), a)
}

type askHumanArgs struct {
	Question string `json:"question"`
	Owner    string `json:"owner"`
}

func askHuman(ctx context.Context, s *Server, a askHumanArgs) (any, error) {
	if err := need("question", a.Question, "owner", a.Owner); err != nil {
		return nil, err
	}
	return s.request(ctx, EventAskHuman, a.Owner, a)
}

type askPersonArgs struct {
	Question    string   `json:"question"`
	Tickets     []string `json:"tickets"`
	Hold        []string `json:"hold"`
	Options     []string `json:"options"`
	Recommended int      `json:"recommended"`
	Reason      string   `json:"reason"`
	Kind        string   `json:"kind,omitempty"`
	Title       string   `json:"title,omitempty"`
	// The requirement the decision would change, and that only the product
	// owner can decide it: together they file it in the tracker.
	RequirementDocument string `json:"requirement_document,omitempty"`
	RequirementVersion  string `json:"requirement_version,omitempty"`
	RequirementClause   string `json:"requirement_clause,omitempty"`
	OnlyProductOwner    bool   `json:"only_product_owner,omitempty"`
	// The tracker changes each option makes, applied once one is chosen.
	Actions []store.TrackerAction `json:"actions,omitempty"`
}

type filedDecision struct {
	Decision int64  `json:"decision"`
	State    string `json:"state"`
}

// askPerson files a decision for a person. The store checks its shape: 2 to
// 4 options, one recommended with a reason, and held tickets among those it
// affects, and a title that is a one-line question. It goes to the
// operator's inbox; the run files it in the tracker too only when it names
// the requirement it would change and that only the product owner can
// decide it.
func askPerson(ctx context.Context, s *Server, a askPersonArgs) (any, error) {
	d, err := decision.File(ctx, s.st, store.PersonDecision{RunID: s.id.RunID, Asker: s.id.Agent, Kind: a.Kind, Question: a.Question,
		Tickets: a.Tickets, Hold: a.Hold, Options: a.Options, Recommended: a.Recommended, Reason: a.Reason, Title: a.Title,
		Requirement:      store.Requirement{Document: a.RequirementDocument, Version: a.RequirementVersion, Clause: a.RequirementClause},
		OnlyProductOwner: a.OnlyProductOwner, Actions: a.Actions})
	if err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	return filedDecision{Decision: d.ID, State: d.State}, nil
}

type ticketRequestArgs struct {
	Summary     string   `json:"summary"`
	Description string   `json:"description"`
	Blocks      []string `json:"blocks"`
	BlockedBy   []string `json:"blocked_by,omitempty"`
	Criterion   string   `json:"criterion,omitempty"`
	Clauses     []string `json:"clauses,omitempty"`
	Criteria    []string `json:"criteria,omitempty"`
	MoveTo      []string `json:"move_to,omitempty"`
	ProposedBy  string   `json:"proposed_by,omitempty"`
	Repo        string   `json:"repo,omitempty"`
	Order       string   `json:"order,omitempty"`
	PersonStep  bool     `json:"person_step,omitempty"`
}

type filedRequest struct {
	Queued   string `json:"queued"`
	Decision int64  `json:"decision"`
}

// ticketRequest records the request for the conductor. A builder's is put
// to a person at once as a decision, since only a person changes what a
// ticket must do; the architect's split parts keep their own flow.
func ticketRequest(ctx context.Context, s *Server, a ticketRequestArgs) (any, error) {
	if err := need("summary", a.Summary); err != nil {
		return nil, err
	}
	r := decision.Request{Ticket: s.id.Ticket, Summary: a.Summary, Description: a.Description, Criterion: a.Criterion, Clauses: a.Clauses,
		Criteria: a.Criteria, MoveTo: a.MoveTo, Blocks: a.Blocks, BlockedBy: a.BlockedBy, ProposedBy: a.ProposedBy, Repo: a.Repo,
		Order: a.Order, PersonStep: a.PersonStep}.WithFiledKeys(ctx, s.st)
	// A builder's request afm could not apply as asked, such as one with no
	// criteria or one moving a criterion to something that is not
	// a ticket, is refused before anything is queued or offered.
	if s.id.Role == RoleBuilder {
		var err error
		if r, err = s.checkBuilderRequest(ctx, r); err != nil {
			return nil, err
		}
	}
	queued, err := s.request(ctx, EventTicketRequest, cmp.Or(s.id.Ticket, s.id.Agent), a)
	if err != nil || s.id.Role != RoleBuilder {
		return queued, err
	}
	d, err := decision.FileRequest(ctx, s.st, s.id.RunID, r)
	if err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	return filedRequest{Queued: EventTicketRequest, Decision: d.ID}, nil
}

// requestBody is what the conductor reads from a request event: who asked,
// and the tool's arguments.
type requestBody struct {
	Agent  string `json:"agent"`
	Ticket string `json:"ticket,omitempty"`
	Args   any    `json:"args"`
}

type queued struct {
	Queued string `json:"queued"`
}

// request records something only the conductor can do (end a turn, file a
// question or a ticket) as an event it acts on, since agents never write to
// the tracker themselves.
func (s *Server) request(ctx context.Context, kind, subject string, args any) (any, error) {
	if err := s.appendEvent(ctx, kind, subject, requestBody{Agent: s.id.Agent, Ticket: s.id.Ticket, Args: args}); err != nil {
		return nil, err
	}
	return queued{Queued: kind}, nil
}
