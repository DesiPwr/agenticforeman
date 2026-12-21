package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The steps of a ticket's build whose times afm keeps, in the
// order a build takes them: starting (moving it in the tracker, reading
// it), bringing its stack up, the builder's turns, afm's checks, QA and
// review, and pushing and opening its pull request.
const (
	StepStart  = "start"
	StepStack  = "stack"
	StepBuild  = "build"
	StepChecks = "checks"
	StepReview = "review"
	StepPR     = "pr"
)

// TicketStepNames are every step, in build order.
var TicketStepNames = []string{StepStart, StepStack, StepBuild, StepChecks, StepReview, StepPR}

// How a step ended: the next step began, the build ended with its pull
// request, or the build stopped there (stalled, interrupted or held).
const (
	StepNext    = "next"
	StepDone    = "done"
	StepStopped = "stopped"
)

// TicketStep is one step of a ticket's build in a run: the repo it was
// built in, the machine that built it ("conductor" or a worker's name),
// when it started and ended (zero while open), and how it ended.
type TicketStep struct {
	ID        int64
	RunID     int64
	Ticket    string
	Repo      string
	Machine   string
	Step      string
	StartedAt time.Time
	EndedAt   time.Time
	Outcome   string
}

// StepFilter narrows ListTicketSteps; a zero field matches every value.
type StepFilter struct {
	RunID   int64
	Ticket  string
	Machine string
}

func checkTicketStep(st TicketStep) error {
	switch {
	case strings.TrimSpace(st.Ticket) == "":
		return fmt.Errorf("a ticket is required")
	case strings.TrimSpace(st.Machine) == "":
		return fmt.Errorf("a machine is required")
	case !slices.Contains(TicketStepNames, st.Step):
		return fmt.Errorf("unknown step %q", st.Step)
	}
	return nil
}

// BeginTicketStep starts st's step now, ending the step of st's ticket
// open in its run first; beginning the step that is open already changes
// nothing. An empty repo is the ticket's in that run, or the run's.
func (s *Store) BeginTicketStep(ctx context.Context, st TicketStep) (TicketStep, error) {
	what := fmt.Sprintf("begin step %s of %s", st.Step, st.Ticket)
	if err := checkTicketStep(st); err != nil {
		return TicketStep{}, fmt.Errorf("%s: %w", what, err)
	}
	repo, err := s.stepRepo(ctx, st)
	if err != nil {
		return TicketStep{}, fmt.Errorf("%s: %w", what, err)
	}
	open, err := s.openTicketStep(ctx, st.RunID, st.Ticket)
	if err == nil && open.Step == st.Step && open.Machine == st.Machine {
		return open, nil
	}
	now := s.now().UTC()
	if err := s.endOpenSteps(ctx, st.RunID, st.Ticket, now, StepNext); err != nil {
		return TicketStep{}, fmt.Errorf("%s: %w", what, err)
	}
	st.Repo, st.StartedAt, st.EndedAt, st.Outcome = repo, now, time.Time{}, ""
	return s.insertTicketStep(ctx, what, st)
}

// AddTicketStep keeps st as given, times and outcome included: a step a
// worker reports once it ended, or a test's.
func (s *Store) AddTicketStep(ctx context.Context, st TicketStep) (TicketStep, error) {
	what := fmt.Sprintf("keep step %s of %s", st.Step, st.Ticket)
	if err := checkTicketStep(st); err != nil {
		return TicketStep{}, fmt.Errorf("%s: %w", what, err)
	}
	if st.StartedAt.IsZero() {
		return TicketStep{}, fmt.Errorf("%s: a start time is required", what)
	}
	repo, err := s.stepRepo(ctx, st)
	if err != nil {
		return TicketStep{}, fmt.Errorf("%s: %w", what, err)
	}
	st.Repo, st.StartedAt = repo, st.StartedAt.UTC()
	return s.insertTicketStep(ctx, what, st)
}

// EndTicketSteps ends the ticket's open step in the run now, with outcome.
// None open is not a miss: a build may end before its first step.
func (s *Store) EndTicketSteps(ctx context.Context, runID int64, ticket, outcome string) error {
	if err := s.endOpenSteps(ctx, runID, ticket, s.now().UTC(), outcome); err != nil {
		return fmt.Errorf("end the steps of %s: %w", ticket, err)
	}
	return nil
}

// ListTicketSteps are the steps f matches, oldest first.
func (s *Store) ListTicketSteps(ctx context.Context, f StepFilter) ([]TicketStep, error) {
	steps, err := queryAll(ctx, s.db, "list ticket steps", scanTicketStep,
		`SELECT `+ticketStepColumns+` FROM ticket_steps
		 WHERE (?1 = 0 OR run_id = ?1) AND (?2 = '' OR ticket_key = ?2) AND (?3 = '' OR machine = ?3)
		 ORDER BY id`, f.RunID, f.Ticket, f.Machine)
	if err != nil {
		return nil, err
	}
	// Sorted on the parsed times, not the text: RFC3339Nano drops trailing
	// zeros, so a stamp's text does not sort as its time does.
	slices.SortStableFunc(steps, func(a, b TicketStep) int { return a.StartedAt.Compare(b.StartedAt) })
	return steps, nil
}

const ticketStepColumns = `id, run_id, ticket_key, repo, machine, step, started_at, ended_at, outcome`

func (s *Store) stepRepo(ctx context.Context, st TicketStep) (string, error) {
	if st.Repo != "" {
		return st.Repo, nil
	}
	return ticketRepo(ctx, s.db, st.RunID, st.Ticket)
}

func (s *Store) openTicketStep(ctx context.Context, runID int64, ticket string) (TicketStep, error) {
	st, err := scanTicketStep(s.db.QueryRowContext(ctx,
		`SELECT `+ticketStepColumns+` FROM ticket_steps WHERE run_id = ? AND ticket_key = ? AND ended_at = '' ORDER BY id DESC LIMIT 1`,
		runID, ticket))
	if err != nil {
		return TicketStep{}, notFound(err, "the open step of "+ticket)
	}
	return st, nil
}

func (s *Store) endOpenSteps(ctx context.Context, runID int64, ticket string, at time.Time, outcome string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE ticket_steps SET ended_at = ?, outcome = ? WHERE run_id = ? AND ticket_key = ? AND ended_at = ''`,
		at.Format(timeLayout), outcome, runID, ticket)
	return err //nolint:wrapcheck // callers say what they were ending
}

func (s *Store) insertTicketStep(ctx context.Context, what string, st TicketStep) (TicketStep, error) {
	var err error
	st.ID, err = insertID(ctx, s.db, what,
		`INSERT INTO ticket_steps (run_id, ticket_key, repo, machine, step, started_at, ended_at, outcome) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		st.RunID, st.Ticket, st.Repo, st.Machine, st.Step, st.StartedAt.Format(timeLayout), optionalStamp(st.EndedAt), st.Outcome)
	if err != nil {
		return TicketStep{}, err
	}
	return st, nil
}

func scanTicketStep(sc scanner) (TicketStep, error) {
	var st TicketStep
	var started, ended string
	if err := sc.Scan(&st.ID, &st.RunID, &st.Ticket, &st.Repo, &st.Machine, &st.Step, &started, &ended, &st.Outcome); err != nil {
		return TicketStep{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	if st.StartedAt, err = parseTime(started); err != nil {
		return TicketStep{}, err
	}
	st.EndedAt, err = parseOptionalTime(ended)
	return st, err
}
