package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// descriptionEditor is a tracker that keeps criteria in the description
// and can rewrite it, but has no criteria write of its own.
type descriptionEditor interface {
	ticketGetter
	tracker.DescriptionWriter
}

// describedCriteria edits criteria through a tracker's description.
type describedCriteria struct{ d descriptionEditor }

func (c describedCriteria) EditCriteria(ctx context.Context, key string, e tracker.CriteriaEdit) error {
	return tracker.EditDescriptionCriteria(ctx, c.d, key, e)
}

// criteriaWriter is how the tracker edits a ticket's criteria: its own
// criteria write, or else a rewrite of the description; nil when it can
// do neither.
func (s *Scheduler) criteriaWriter() tracker.CriteriaWriter {
	if w, ok := s.d.Tracker.(tracker.CriteriaWriter); ok {
		return w
	}
	if d, ok := s.d.Tracker.(descriptionEditor); ok {
		return describedCriteria{d}
	}
	return nil
}

// checkMovable fails unless the request's criterion is one of its ticket's
// criteria, found as tracker.FindCriterion does, so nothing is filed or
// edited for a criterion that is not there. It returns r quoting the
// criterion as the ticket has it, so it moves with its links and marks,
// and whether a person has already taken it off by hand. A tracker that
// cannot edit criteria leaves the move to a person, so there is nothing to
// check.
func (s *Scheduler) checkMovable(ctx context.Context, d store.PersonDecision, r decision.Request) (decision.Request, bool, error) {
	g, ok := s.d.Tracker.(ticketGetter)
	if !ok || s.criteriaWriter() == nil {
		return r, false, nil
	}
	t, err := g.Get(ctx, r.Ticket)
	if err != nil {
		return r, false, fmt.Errorf("read %s: %w", r.Ticket, err)
	}
	items := tracker.CriteriaItems(t.Description)
	found, err := tracker.FindCriterion(items, r.Criterion)
	if err != nil {
		// Only a source with nothing like it can have had it taken off: one
		// the quote fits twice, or all but fits, is reported.
		if moved, ok := s.movedByHand(ctx, g, d, r); ok {
			if !tracker.MayHave(items, r.Criterion) {
				return quoting(r, moved), true, nil
			}
			err = fmt.Errorf("%w; it still has one that reads like it (reword that one if it is another criterion)", err)
		}
		return r, false, fmt.Errorf("%s: %w", r.Ticket, err)
	}
	r = quoting(r, found)
	// An earlier try that moved the source's clauses and then failed took
	// them off it: they are not held against the retry that finishes it.
	if s.sourceClausesMoved(ctx, d.ID, r.Ticket) {
		return r, false, nil
	}
	carried, err := s.carriedClauses(ctx, r.Ticket, t.Description)
	if err != nil {
		return r, false, err
	}
	for _, c := range r.Clauses {
		if !slices.Contains(carried, c) {
			return r, false, fmt.Errorf("requirement clause %s is not one %s carries (its Requirements section and afm's ledger name %s)",
				c, r.Ticket, cmp.Or(strings.Join(carried, ", "), "none"))
		}
	}
	return r, false, nil
}

// movedByHand reports whether a criterion gone from its ticket is where
// the request puts it: on every ticket it moves to or, for a split, afm
// filed the new ticket already. It returns the criterion as it now reads.
func (s *Scheduler) movedByHand(ctx context.Context, g ticketGetter, d store.PersonDecision, r decision.Request) (string, bool) {
	if len(r.MoveTo) == 0 {
		return r.Criterion, s.requestFiled(ctx, d.ID) != ""
	}
	found := r.Criterion
	for _, key := range r.MoveTo {
		t, err := g.Get(ctx, key)
		if err != nil {
			return "", false
		}
		if found, err = tracker.FindCriterion(tracker.CriteriaItems(t.Description), r.Criterion); err != nil {
			return "", false
		}
	}
	return found, true
}

// quoting is r with its criterion, wherever it lists it, reading as
// criterion does.
func quoting(r decision.Request, criterion string) decision.Request {
	was := r.Criterion
	r.Criteria = slices.Clone(r.Criteria)
	for i, c := range r.Criteria {
		if tracker.SameCriterion(c, was) {
			r.Criteria[i] = criterion
		}
	}
	r.Criterion = criterion
	return r
}

// moveCriterion moves the request's criterion in the tracker: added to
// each ticket it moves to, or, for a split, onto the ticket filed with it,
// linked to the source as the request orders it; then removed from the
// source. The
// clauses it carries move with it, in each ticket's Requirements and in
// afm's ledger. A person's note on a move to existing tickets is read
// into the edits first (moveEdits). The source loses it last, so a step
// that fails leaves the criterion on it rather than on no ticket. Each
// step is recorded on its ticket, and a failure names what was done
// before it.
func (s *Scheduler) moveCriterion(ctx context.Context, d store.PersonDecision, r decision.Request, filed string, byHand bool) error {
	w := s.criteriaWriter()
	if w == nil {
		why := fmt.Sprintf("afm cannot edit criteria in this tracker; decision %d for %s was to %s", d.ID, r.Ticket, r.What())
		for _, key := range r.MoveTo {
			s.leaveToOperator(ctx, key, []string{r.Criterion}, nil, why)
		}
		s.leaveToOperator(ctx, r.Ticket, nil, []string{r.Criterion}, why)
		return nil
	}
	split := splitsOff(r)
	if split && filed == "" {
		// The tracker cannot file tickets: a person files it, so the
		// source keeps the criterion until they do.
		return nil
	}
	edits, err := s.moveEdits(ctx, d, r, filed)
	if err != nil {
		return movedSoFar(err, nil, r.Ticket)
	}
	m := &move{s: s, w: w, d: d, r: r, byHand: byHand, to: cmp.Or(strings.Join(r.MoveTo, ", "), filed)}
	if split {
		m.done = append(m.done, "filed "+filed+" with it")
		l := splitLinkOf(r, filed)
		if err := s.linkSplit(ctx, l); err != nil {
			return movedSoFar(err, m.done, r.Ticket)
		}
		s.recordStep(ctx, appliedBody{Decision: d.ID, Ticket: r.Ticket, By: d.AnsweredBy, Step: StepLinked,
			Detail: "Split off: " + l.words() + ".", Filed: filed, Link: l.String()})
		m.done = append(m.done, l.words())
	}
	for _, e := range edits {
		if err := m.apply(ctx, e); err != nil {
			return movedSoFar(err, m.done, r.Ticket)
		}
	}
	return nil
}

// splitLink is the tracker link between a split ticket and its source.
type splitLink struct {
	from, to string
	kind     tracker.LinkKind
}

// String is the link as appliedBody.Link records it, "B blocks A".
func (l splitLink) String() string { return fmt.Sprintf("%s %s %s", l.from, l.kind, l.to) }

// words is the link as a step and a failure say it.
func (l splitLink) words() string {
	if l.kind == tracker.LinkBlocks {
		return fmt.Sprintf("linked %s as blocking %s", l.from, l.to)
	}
	return fmt.Sprintf("linked %s as related to %s", l.from, l.to)
}

// splitLinkOf is how filed, split off r's ticket, links to it, as r says it
// runs: before its source, the part the source needs merges
// first and blocks it; after it, the source blocks it; neither,
// or nothing said, they relate, so no block the request did not ask for
// holds either up.
//
// Only the order decides: the source named in its blocks or blocked_by is
// not read, as builders named it there the wrong way round.
func splitLinkOf(r decision.Request, filed string) splitLink {
	switch r.Order {
	case decision.OrderBefore:
		return splitLink{from: filed, to: r.Ticket, kind: tracker.LinkBlocks}
	case decision.OrderAfter:
		return splitLink{from: r.Ticket, to: filed, kind: tracker.LinkBlocks}
	}
	return splitLink{from: filed, to: r.Ticket, kind: tracker.LinkRelates}
}

// linkSplit makes l in the tracker.
func (s *Scheduler) linkSplit(ctx context.Context, l splitLink) error {
	c, ok := s.d.Tracker.(creator)
	if !ok {
		return errors.New("the tracker cannot link tickets")
	}
	if err := c.Link(ctx, l.from, l.to, l.kind); err != nil {
		return fmt.Errorf("%s failed: %w", l.words(), err)
	}
	return nil
}

// splitsOff reports whether r splits its criterion off into a new ticket.
func splitsOff(r decision.Request) bool {
	return r.Criterion != "" && len(r.MoveTo) == 0
}

// movedSoFar is err with what the move did before it, and that the source
// keeps the criterion.
func movedSoFar(err error, done []string, source string) error {
	if len(done) == 0 {
		return fmt.Errorf("%w; nothing was changed, and %s keeps the criterion", err, source)
	}
	return fmt.Errorf("%w; afm had %s, and %s keeps the criterion", err, strings.Join(done, ", "), source)
}

// failRequest reports a ticket request whose tracker changes failed: a
// step on its ticket saying why and what was done, and the decision open
// again for its person with what to do by hand, so its ticket stays held.
// Answering it again tries once more: what was done is not done twice. One
// that fails as it did last time is not reported again.
func (s *Scheduler) failRequest(ctx context.Context, d store.PersonDecision, r decision.Request, err error) {
	hand := s.byHand(ctx, d, r)
	if d.ApplyError != unappliedWhy(d, err, hand) {
		s.requestStep(ctx, d, r.Ticket, StepCriteriaFailed, fmt.Sprintf("Could not %s: %v.", r.What(), err), "")
	}
	s.reopenUnapplied(ctx, d, err, hand)
}

// byHand says how a person makes r's tracker changes themselves, and how
// to answer the decision once they have.
func (s *Scheduler) byHand(ctx context.Context, d store.PersonDecision, r decision.Request) string {
	const lead = "To do it by hand instead: "
	ask := fmt.Sprintf("answer option %d, so afm leaves the tickets to you, then run afm resume %s once it can carry on.", decision.RequestAsk, r.Ticket)
	clauses := ""
	if len(r.Clauses) > 0 {
		clauses = fmt.Sprintf(" Move requirement %s with it.", strings.Join(r.Clauses, ", "))
	}
	apply := fmt.Sprintf("answer option %d: afm sees it is done and carries on.", decision.RequestApply)
	switch filed := s.requestFiled(ctx, d.ID); {
	case r.Criterion == "":
		return fmt.Sprintf("%sfile a ticket titled %q with the criteria %s, then answer option %d, so afm files nothing.",
			lead, r.Summary, quoted(r.AllCriteria()), decision.RequestReject)
	case len(r.MoveTo) > 0:
		return fmt.Sprintf("%sadd the criterion %q to %s and take it off %s.%s Then %s",
			lead, r.Criterion, strings.Join(r.MoveTo, ", "), r.Ticket, clauses, apply)
	case filed != "":
		return fmt.Sprintf("%stake the criterion %q off %s; %s is filed with it.%s Then %s", lead, r.Criterion, r.Ticket, filed, clauses, apply)
	}
	return fmt.Sprintf("%sfile a ticket titled %q with the criterion %q and take it off %s.%s Then %s",
		lead, r.Summary, r.Criterion, r.Ticket, clauses, ask)
}

// requestMoved reports whether an earlier try of applying decision id
// already took its criterion off its ticket.
func (s *Scheduler) requestMoved(ctx context.Context, id int64) bool {
	evs, err := s.d.Decisions.DecisionEvents(ctx, EventDecisionApplied, id)
	if err != nil {
		s.log.Warn("read what applying a ticket request did", "decision", id, "err", err)
		return false
	}
	for _, e := range evs {
		var b appliedBody
		if json.Unmarshal([]byte(e.Body), &b) == nil && b.Step == StepMoved {
			return true
		}
	}
	return false
}

// sourceClausesMoved reports whether an earlier try of applying decision
// id already moved source's clauses off it (a requirements step on it).
func (s *Scheduler) sourceClausesMoved(ctx context.Context, id int64, source string) bool {
	evs, err := s.d.Decisions.DecisionEvents(ctx, EventDecisionApplied, id)
	if err != nil {
		s.log.Warn("read what applying a ticket request did", "decision", id, "err", err)
		return false
	}
	return slices.ContainsFunc(evs, func(e store.Event) bool {
		var b appliedBody
		return json.Unmarshal([]byte(e.Body), &b) == nil && b.Step == StepRequirements && b.Ticket == source
	})
}

// parentOf is the key of the ticket key sits under, "" when it has none
// or cannot be read.
func (s *Scheduler) parentOf(ctx context.Context, key string) string {
	g, ok := s.d.Tracker.(ticketGetter)
	if !ok {
		return ""
	}
	t, err := g.Get(ctx, key)
	if err != nil {
		s.log.Warn("read a ticket's parent", "ticket", key, "err", err)
		return ""
	}
	return t.Parent
}
