package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// What a decision ruled on, as Decision.Kind says it.
const (
	DecisionLease    = "lease"    // a builder's claim on a surface, granted or refused
	DecisionContract = "contract" // a proposed contract version, frozen or refused
	DecisionChange   = "change"   // a request to change a frozen contract
	DecisionStall    = "stall"    // a stalled ticket: retry, split or hold
	DecisionQuestion = "question" // a builder's question to the architect: answered, passed or raised
	DecisionSchema   = "schema"   // the DB agent's review of a table change
	DecisionPlan     = "plan"     // a question settled while planning
	DecisionPerson   = "person"   // a person's answer to a decision put to them
	DecisionOther    = "other"    // any other, such as one the hub's decide tool records
)

// Decision is one of the architect's decisions, kept as a structured record
// so later agents and people can reread it cheaply.
type Decision struct {
	ID        int64
	RunID     int64
	Kind      string // one of the Decision kinds; empty is kept as other
	Question  string
	Answer    string
	Reason    string
	Tickets   []string // the tickets the decision affects
	CreatedAt time.Time
}

// RecordDecision stores a decision and returns it with its ID and time
// filled in. The run must exist.
func (s *Store) RecordDecision(ctx context.Context, d Decision) (Decision, error) {
	what := fmt.Sprintf("record decision in run %d", d.RunID)
	tickets, err := json.Marshal(d.Tickets)
	if err != nil {
		return Decision{}, fmt.Errorf("%s: %w", what, err)
	}
	d.Kind = cmp.Or(d.Kind, DecisionOther)
	now := s.now().UTC()
	id, err := insertID(ctx, s.db, what,
		`INSERT INTO decisions (run_id, kind, question, answer, reason, tickets, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		d.RunID, d.Kind, d.Question, d.Answer, d.Reason, string(tickets), now.Format(timeLayout))
	if err != nil {
		return Decision{}, err
	}
	d.ID, d.CreatedAt = id, now
	return d, nil
}

// ListDecisions returns a run's decisions in the order they were made.
func (s *Store) ListDecisions(ctx context.Context, runID int64) ([]Decision, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list decisions in run %d", runID), scanDecision,
		`SELECT id, run_id, kind, question, answer, reason, tickets, created_at FROM decisions WHERE run_id = ? ORDER BY id`, runID)
}

func scanDecision(sc scanner) (Decision, error) {
	var d Decision
	var tickets, created string
	if err := sc.Scan(&d.ID, &d.RunID, &d.Kind, &d.Question, &d.Answer, &d.Reason, &tickets, &created); err != nil {
		return Decision{}, err //nolint:wrapcheck // queryAll wraps
	}
	if err := json.Unmarshal([]byte(tickets), &d.Tickets); err != nil {
		return Decision{}, fmt.Errorf("decision %d tickets: %w", d.ID, err)
	}
	var err error
	if d.CreatedAt, err = parseTime(created); err != nil {
		return Decision{}, err
	}
	return d, nil
}

// RepoDecisions returns the decisions of every run in repo, oldest first.
// Decisions are kept per repo, so the next epic's architect reads them
// instead of deciding again.
func (s *Store) RepoDecisions(ctx context.Context, repo string) ([]Decision, error) {
	if repo == "" {
		return nil, errors.New("repo decisions: a repo is required")
	}
	return queryAll(ctx, s.db, "decisions in "+repo, scanDecision,
		`SELECT d.id, d.run_id, d.kind, d.question, d.answer, d.reason, d.tickets, d.created_at
		 FROM decisions d JOIN runs r ON r.id = d.run_id WHERE r.repo = ? COLLATE NOCASE ORDER BY d.id`, repo)
}
