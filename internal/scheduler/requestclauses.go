package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// ticketEdit is one ticket's part of applying a ticket request: the
// criteria it loses and gains, and the requirement clauses it gains and
// loses with them.
type ticketEdit struct {
	key      string
	criteria tracker.CriteriaEdit
	clauses  tracker.RequirementsEdit
}

// describedRequirements edits Requirements through a tracker's
// description.
type describedRequirements struct{ d descriptionEditor }

func (c describedRequirements) EditRequirements(ctx context.Context, key string, e tracker.RequirementsEdit) error {
	return tracker.EditDescriptionRequirements(ctx, c.d, key, e)
}

// requirementsWriter is how the tracker edits a ticket's Requirements
// section: its own write, or else a rewrite of the description; nil when
// it can do neither.
func (s *Scheduler) requirementsWriter() tracker.RequirementsWriter {
	if w, ok := s.d.Tracker.(tracker.RequirementsWriter); ok {
		return w
	}
	if d, ok := s.d.Tracker.(descriptionEditor); ok {
		return describedRequirements{d}
	}
	return nil
}

// carriedClauses are the clauses key carries: those its Requirements
// section lists, desc being its description, and those afm's ledger
// records it carrying.
func (s *Scheduler) carriedClauses(ctx context.Context, key, desc string) ([]string, error) {
	out := tracker.RequirementsItems(desc)
	if s.d.Ledger == nil {
		return out, nil
	}
	led, err := s.d.Ledger.TicketClauses(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("read the clauses %s carries: %w", key, err)
	}
	for _, c := range led {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

// moveEdits are the edits applying r makes, the source's last. As asked,
// each target gains the criterion and its clauses and the source loses
// both. A person's note on a move to existing tickets is read by the
// architect instead, which may split the criterion between source and
// target; its edits are checked here again, in conductor code, and a note
// it cannot apply is an error saying why, which puts the decision back.
func (s *Scheduler) moveEdits(ctx context.Context, d store.PersonDecision, r decision.Request, filed string) ([]ticketEdit, error) {
	if strings.TrimSpace(d.Note) == "" || len(r.MoveTo) == 0 {
		return asAsked(r, filed), nil
	}
	if s.d.RequestNotes == nil {
		return nil, errors.New("the answer has a note, and afm has no agent to read it into edits; answer again without the note, or make the edits by hand and reject the request")
	}
	n, err := s.requestNote(ctx, d, r)
	if err != nil {
		return nil, err
	}
	got, err := s.d.RequestNotes.ApplyRequestNote(ctx, n)
	if err != nil {
		return nil, fmt.Errorf("reading the note into edits failed: %w", err)
	}
	if got.Cannot != "" {
		return nil, fmt.Errorf("the note cannot be applied: %s", got.Cannot)
	}
	if err := plan.CheckRequestEdits(got, n); err != nil {
		return nil, fmt.Errorf("the note's edits cannot be made: %w", err)
	}
	return noteEdits(got, r), nil
}

// noteEdits are the edits a note was read into, the source's last.
func noteEdits(got plan.RequestEdits, r decision.Request) []ticketEdit {
	var out []ticketEdit
	var source *ticketEdit
	for _, e := range got.Edits {
		for i, a := range e.Add {
			// The moved criterion, retyped, keeps the ticket's own text.
			if tracker.SameCriterion(a, r.Criterion) {
				e.Add[i] = r.Criterion
			}
		}
		te := ticketEdit{key: e.Ticket, criteria: tracker.CriteriaEdit{Add: e.Add, Remove: e.Remove},
			clauses: tracker.RequirementsEdit{Add: e.AddClauses, Remove: e.RemoveClauses}}
		if e.Ticket == r.Ticket {
			source = &te
			continue
		}
		out = append(out, te)
	}
	if source != nil {
		out = append(out, *source)
	}
	return out
}

// asAsked are the edits of r as its builder asked: filed, for a split, is
// the ticket that already has the criterion.
func asAsked(r decision.Request, filed string) []ticketEdit {
	var out []ticketEdit
	if splitsOff(r) {
		out = append(out, ticketEdit{key: filed, clauses: tracker.RequirementsEdit{Add: r.Clauses}})
	}
	for _, key := range r.MoveTo {
		out = append(out, ticketEdit{key: key, criteria: tracker.CriteriaEdit{Add: []string{r.Criterion}}, clauses: tracker.RequirementsEdit{Add: r.Clauses}})
	}
	return append(out, ticketEdit{key: r.Ticket, criteria: tracker.CriteriaEdit{Remove: []string{r.Criterion}}, clauses: tracker.RequirementsEdit{Remove: r.Clauses}})
}

// requestNote is what the architect is shown of r and its answer.
func (s *Scheduler) requestNote(ctx context.Context, d store.PersonDecision, r decision.Request) (plan.RequestNote, error) {
	n := plan.RequestNote{Decision: d, Source: r.Ticket, Criterion: r.Criterion, MoveTo: r.MoveTo, Clauses: r.Clauses}
	g, ok := s.d.Tracker.(ticketGetter)
	if !ok {
		return n, nil
	}
	for _, key := range slices.Concat([]string{r.Ticket}, r.MoveTo) {
		t, err := g.Get(ctx, key)
		if err != nil {
			return plan.RequestNote{}, fmt.Errorf("read %s: %w", key, err)
		}
		n.Tickets = append(n.Tickets, plan.Ticket{Key: t.Key, Title: t.Title, Description: t.Description})
		if key == r.Ticket {
			carried, err := s.carriedClauses(ctx, key, t.Description)
			if err != nil {
				return plan.RequestNote{}, err
			}
			n.Carried = carried
		}
	}
	return n, nil
}

// move is one ticket request's edits being made, and what is done so far.
type move struct {
	s     *Scheduler
	w     tracker.CriteriaWriter
	d     store.PersonDecision
	r     decision.Request
	named string
	to    string
	done  []string
	// byHand says a person already took the criterion off the source.
	byHand bool
}

// apply makes one ticket's edit, each part recorded as a step of the
// decision, then one comment saying what moved. A target gains its
// criteria, then its clauses. The source loses its clauses first and its
// criterion last: its moved step, which a retry reads as the whole move
// done (requestMoved), is recorded only once everything else is, so a
// failure before it is finished by answering again. Each part can be made
// twice: adding what is there and removing what is gone change nothing.
func (m *move) apply(ctx context.Context, e ticketEdit) error {
	source := e.key == m.r.Ticket
	if source && m.byHand {
		e.criteria.Remove = nil
	}
	criteria := len(e.criteria.Add)+len(e.criteria.Remove) > 0
	if !criteria && e.clauses.Empty() {
		return nil
	}
	var note string
	if source {
		var err error
		if note, err = m.clauses(ctx, e); err != nil {
			return err
		}
	}
	if criteria {
		if err := m.w.EditCriteria(ctx, e.key, e.criteria); err != nil {
			return fmt.Errorf("editing %s's criteria failed: %w", e.key, err)
		}
		m.criteriaStep(ctx, e, source)
	}
	if !source {
		var err error
		if note, err = m.clauses(ctx, e); err != nil {
			return err
		}
	}
	m.s.comment(ctx, e.key, m.commentFor(e, source)+note)
	return nil
}

func (m *move) criteriaStep(ctx context.Context, e ticketEdit, source bool) {
	r := m.r
	if !source {
		m.s.requestStep(ctx, m.d, e.key, StepCriteria, fmt.Sprintf("Added %s from %s.", quoted(e.criteria.Add), r.Ticket), "")
		m.done = append(m.done, "added it to "+e.key)
		return
	}
	detail := fmt.Sprintf("Removed %s, moved to %s.", quoted(e.criteria.Remove), m.to)
	if len(e.criteria.Add) > 0 {
		detail = fmt.Sprintf("Removed %s, moved to %s; kept %s.", quoted(e.criteria.Remove), m.to, quoted(e.criteria.Add))
	}
	m.s.requestStep(ctx, m.d, e.key, StepMoved, detail, "")
	m.done = append(m.done, "took it off "+e.key)
}

// clauses moves e's clauses in the ticket's Requirements and in afm's
// ledger, returning what the ticket's comment adds about them. A tracker
// that cannot edit Requirements leaves that to a person, and says so.
func (m *move) clauses(ctx context.Context, e ticketEdit) (string, error) {
	if e.clauses.Empty() {
		return "", nil
	}
	var note strings.Builder
	if len(e.clauses.Add) > 0 {
		fmt.Fprintf(&note, " Its Requirements gained %s.", strings.Join(e.clauses.Add, ", "))
	}
	if len(e.clauses.Remove) > 0 {
		fmt.Fprintf(&note, " Its Requirements lost %s, which no criterion left on it carries.", strings.Join(e.clauses.Remove, ", "))
	}
	err := tracker.ErrUnsupported
	if rw := m.s.requirementsWriter(); rw != nil {
		err = rw.EditRequirements(ctx, e.key, e.clauses)
	}
	switch {
	case errors.Is(err, tracker.ErrUnsupported):
		note.WriteString("\n\nThe tracker cannot edit the Requirements section, so a person must make that change.")
	case err != nil:
		return "", fmt.Errorf("editing %s's Requirements failed: %w", e.key, err)
	}
	if err := m.ledger(ctx, e); err != nil {
		return "", err
	}
	m.s.requestStep(ctx, m.d, e.key, StepRequirements, strings.TrimSpace(note.String()), "")
	m.done = append(m.done, "moved its clauses on "+e.key)
	return note.String(), nil
}

// ledger records e's clauses in afm's ledger: the ticket carries those it
// gains and no longer those it loses. A clause no intake has is not afm's
// to record.
func (m *move) ledger(ctx context.Context, e ticketEdit) error {
	l := m.s.d.Ledger
	if l == nil {
		return nil
	}
	for _, c := range e.clauses.Add {
		err := l.SetLedger(ctx, store.LedgerEntry{Clause: c, Ticket: e.key, State: store.LedgerCarried})
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("recording %s as carrying %s failed: %w", e.key, c, err)
		}
	}
	for _, c := range e.clauses.Remove {
		err := l.RemoveCarrier(ctx, c, e.key)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("taking %s off %s's carriers failed: %w", e.key, c, err)
		}
	}
	return nil
}

// commentFor is what e's ticket is told moved, before its clauses.
func (m *move) commentFor(e ticketEdit, source bool) string {
	r := m.r
	switch {
	case source && len(e.criteria.Add) > 0:
		return fmt.Sprintf("afm moved part of the criterion %q off this ticket to %s, as its %s. It keeps %s.", r.Criterion, m.to, m.named, quoted(e.criteria.Add))
	case source && len(e.criteria.Remove) > 0:
		return fmt.Sprintf("afm moved the criterion %q off this ticket to %s, as its %s.", r.Criterion, m.to, m.named)
	case source:
		return fmt.Sprintf("afm applied this ticket's %s.", m.named)
	case len(e.criteria.Add) == 1 && tracker.SameCriterion(e.criteria.Add[0], r.Criterion):
		return fmt.Sprintf("afm moved the criterion %q here from %s, as %s's %s.", r.Criterion, r.Ticket, r.Ticket, m.named)
	case len(e.criteria.Add) > 0:
		return fmt.Sprintf("afm moved %s here from %s, part of its criterion %q, as %s's %s.", quoted(e.criteria.Add), r.Ticket, r.Criterion, r.Ticket, m.named)
	}
	return fmt.Sprintf("afm split this ticket off %s, as %s's %s.", r.Ticket, r.Ticket, m.named)
}

// quoted is each text quoted, joined by "and".
func quoted(texts []string) string {
	q := make([]string, len(texts))
	for i, t := range texts {
		q[i] = fmt.Sprintf("%q", t)
	}
	return strings.Join(q, " and ")
}
