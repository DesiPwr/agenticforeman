package plan

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Events the planner records under ProgressSubject as it goes, so a plan
// being made can be shown before it is saved. EventPlanAsking's body is an
// asking, and EventPlanTicket's a Planned.
const (
	EventPlanAsking = "plan_asking"
	EventPlanTicket = "plan_ticket"
	ProgressSubject = "plan"
)

// EventTicketRouted is recorded on each ticket placed in one of a plan's
// several repos; its body is a Routed.
const EventTicketRouted = "ticket_routed"

// Routed is the repo a ticket was placed in, owner/name, and why.
type Routed struct {
	Repo string `json:"repo"`
	Why  string `json:"why,omitempty"`
}

// asking is what the architect is asked now, of a plan of Total tickets.
// An empty Question says it is asked nothing.
type asking struct {
	Total    int    `json:"total"`
	Question string `json:"question"`
}

// Planned is one ticket the architect has placed so far: the surfaces it
// produces and consumes, its size, the planned tickets it builds on and, in
// a plan of several repos, the repo it is built in and why, or, when it was
// held for a person, why. At is when it was recorded.
type Planned struct {
	Key      string    `json:"key"`
	Repo     string    `json:"repo,omitempty"`
	RepoWhy  string    `json:"repo_why,omitempty"`
	Produces []string  `json:"produces,omitempty"`
	Consumes []string  `json:"consumes,omitempty"`
	Size     string    `json:"size,omitempty"`
	BuildsOn []string  `json:"builds_on,omitempty"`
	Held     string    `json:"held,omitempty"`
	At       time.Time `json:"-"`
}

// Progress is how far a plan being made has got: the tickets planned of
// the total, what the architect is asked now, and each ticket planned so
// far, oldest first.
type Progress struct {
	Total    int
	Planned  int
	Question string
	Tickets  []Planned
}

// progressEvents reads a run's events about one subject. *store.Store is one.
type progressEvents interface {
	ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error)
}

// ReadProgress is how far run runID's plan has got, from what the planner
// recorded; zero before it started.
func ReadProgress(ctx context.Context, ev progressEvents, runID int64) (Progress, error) {
	evs, err := ev.ListSubjectEvents(ctx, runID, ProgressSubject, EventPlanAsking, EventPlanTicket)
	if err != nil {
		return Progress{}, err //nolint:wrapcheck // store errors say what failed
	}
	var out Progress
	for _, e := range evs {
		if e.Kind == EventPlanAsking {
			var a asking
			if err := json.Unmarshal([]byte(e.Body), &a); err != nil {
				return Progress{}, fmt.Errorf("read run %d's plan progress: %w", runID, err)
			}
			out.Total, out.Question = a.Total, a.Question
			continue
		}
		var t Planned
		if err := json.Unmarshal([]byte(e.Body), &t); err != nil {
			return Progress{}, fmt.Errorf("read run %d's plan progress: %w", runID, err)
		}
		t.At = e.CreatedAt
		out.Tickets = append(out.Tickets, t)
	}
	out.Planned = len(out.Tickets)
	return out, nil
}

// asking records what the architect is asked now, of a plan of total
// tickets; an empty question says it is asked nothing more.
func (p *Planner) asking(ctx context.Context, total int, question string) error {
	return p.progress(ctx, EventPlanAsking, asking{Total: total, Question: question})
}

// planned records one ticket placed: classified, or held for a person.
func (p *Planner) planned(ctx context.Context, t Planned) error {
	return p.progress(ctx, EventPlanTicket, t)
}

// routedAll records each of tickets as routed.
func (p *Planner) routedAll(ctx context.Context, tickets []Ticket) error {
	for _, t := range tickets {
		if err := p.routed(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

// routed records that t was placed in its repo, on t, so each ticket's
// repo and why are a step on GET /events as the architect routes it.
func (p *Planner) routed(ctx context.Context, t Ticket) error {
	b, err := json.Marshal(Routed{Repo: t.Repo, Why: t.RepoWhy})
	if err != nil {
		return fmt.Errorf("plan: record %s's repo: %w", t.Key, err)
	}
	if _, err := p.graph.AppendEvent(ctx, store.Event{RunID: p.cfg.RunID, Kind: EventTicketRouted, Subject: t.Key, Body: string(b)}); err != nil {
		return fmt.Errorf("plan: record %s's repo: %w", t.Key, err)
	}
	return nil
}

func (p *Planner) progress(ctx context.Context, kind string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("plan: record progress: %w", err)
	}
	if _, err := p.graph.AppendEvent(ctx, store.Event{RunID: p.cfg.RunID, Kind: kind, Subject: ProgressSubject, Body: string(b)}); err != nil {
		return fmt.Errorf("plan: record progress: %w", err)
	}
	return nil
}
