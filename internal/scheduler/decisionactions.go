package scheduler

import (
	"cmp"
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

// StepMoved is the step of applying a decision whose chosen option moved
// criteria off the ticket, onto another or onto the ticket it filed.
const StepMoved = "moved"

// applyActions makes the tracker changes the chosen option carries, in
// conductor code, before the architect is asked and before any held ticket
// resumes, and reads each change back. Each affected ticket's builder is
// told its criteria as they now read. A ticket an earlier try filed is
// found by its step and never filed again; the edits only take out or add
// what is missing, so trying again repeats nothing.
func (s *Scheduler) applyActions(ctx context.Context, l *loop, a *applying) error {
	for i, act := range a.d.Actions {
		if act.Option != a.d.Answer {
			continue
		}
		if err := s.applyAction(ctx, a, i+1, act); err != nil {
			return fmt.Errorf("%s: %w", actionWhat(act), err)
		}
	}
	slices.Sort(a.moved)
	for _, key := range slices.Compact(a.moved) {
		criteria, err := s.readCriteria(ctx, key)
		if err != nil {
			return err
		}
		a.tell[key] = append(a.tell[key], "Your ticket's Acceptance criteria were changed in the tracker for this decision. They now read:\n\n"+criteria)
		if t, ok := l.known[key]; ok {
			t.Description = tracker.ReplaceCriteria(t.Description, criteria)
			l.known[key] = t
		}
	}
	return nil
}

// actionWhat says what an action does, in words.
func actionWhat(act store.TrackerAction) string {
	quoted := make([]string, len(act.Criteria))
	for i, c := range act.Criteria {
		quoted[i] = strconv.Quote(c)
	}
	what := strings.Join(quoted, ", ")
	switch {
	case act.Files() && act.From != "":
		return fmt.Sprintf("file %q with %s moved off %s", act.Title, what, act.From)
	case act.Files():
		return fmt.Sprintf("file %q with %s", act.Title, what)
	}
	return fmt.Sprintf("move %s from %s to %s", what, act.From, act.To)
}

// applyAction carries out one action, number n of the decision's.
func (s *Scheduler) applyAction(ctx context.Context, a *applying, n int, act store.TrackerAction) error {
	g, canGet := s.d.Tracker.(ticketGetter)
	if !canGet {
		return errCannotRewrite
	}
	act.Criteria = asTicketsHave(ctx, g, act.Criteria, act.From, act.To)
	to, err := s.actionTarget(ctx, a, n, act, g)
	if err != nil {
		return err
	}
	if act.From != "" {
		if err := s.editItems(ctx, g, act.From, func(items []string) []string { return dropCriteria(items, act.Criteria) }); err != nil {
			return err
		}
	}
	if err := readBack(ctx, g, act.From, to, act.Criteria); err != nil {
		return err
	}
	s.noteAction(ctx, a, act, to)
	return nil
}

// actionTarget gives the criteria to the ticket that carries them: the
// new one, filed unless an earlier try filed it, or the existing to. Until
// an earlier try got them there, it checks they are all on the ticket they
// move off: once they are, a try again finds them gone from it, as it
// should.
func (s *Scheduler) actionTarget(ctx context.Context, a *applying, n int, act store.TrackerAction, g ticketGetter) (string, error) {
	filed := s.actionFiled(ctx, a.d.ID, n)
	if act.Files() && filed == "" {
		var err error
		if filed, err = handFiled(ctx, g, a.d, act); err != nil {
			return "", err
		}
		if filed != "" {
			s.recordStep(ctx, appliedBody{Decision: a.d.ID, Ticket: cmp.Or(act.From, a.d.Tickets[0]), By: a.d.AnsweredBy, Step: StepFiled,
				Action: n, Detail: fmt.Sprintf("Took %s, filed by hand, as the ticket for decision %d.", filed, a.d.ID), Filed: filed})
		}
	}
	there := filed != "" || (!act.Files() && onTicket(ctx, g, act.To, act.Criteria) == nil)
	if act.From != "" && !there {
		if err := onTicket(ctx, g, act.From, act.Criteria); err != nil {
			return "", err
		}
	}
	switch {
	case act.Files() && filed != "":
		return filed, nil
	case act.Files():
		return s.fileForAction(ctx, a, n, act)
	}
	return act.To, s.editItems(ctx, g, act.To, func(items []string) []string { return addCriteria(items, act.Criteria) })
}

// noteAction records a carried-out action: a step on the ticket the
// criteria moved off, the sentence for each ticket whose criteria changed,
// and what its builder is told.
func (s *Scheduler) noteAction(ctx context.Context, a *applying, act store.TrackerAction, to string) {
	if act.From != "" {
		detail := fmt.Sprintf("Moved %d criteria to %s for decision %d: %s.", len(act.Criteria), to, a.d.ID, strings.Join(act.Criteria, "; "))
		s.applyStep(ctx, a, act.From, StepMoved, detail)
		a.changed[act.From] = append(a.changed[act.From], fmt.Sprintf("Some acceptance criteria moved from this ticket to %s.", to))
		a.tell[act.From] = append(a.tell[act.From], fmt.Sprintf("These criteria moved off your ticket to %s; do not build them here:\n\n* %s",
			to, strings.Join(act.Criteria, "\n* ")))
		a.moved = append(a.moved, act.From)
	}
	if !act.Files() {
		a.changed[to] = append(a.changed[to], fmt.Sprintf("Some acceptance criteria moved here from %s.", act.From))
		a.moved = append(a.moved, to)
	}
}

// fileForAction files the action's new ticket, related to the ticket its
// criteria come off, and records it as a step of applying the decision
// before anything else, so a later try finds it rather than files it
// twice.
func (s *Scheduler) fileForAction(ctx context.Context, a *applying, n int, act store.TrackerAction) (string, error) {
	c, ok := s.d.Tracker.(creator)
	if !ok {
		return "", errors.New("the tracker cannot file tickets, so a person must file it")
	}
	if err := s.allowOne(ctx); err != nil {
		return "", err
	}
	// The criteria come last, so nothing after them reads as one.
	desc := strings.TrimSpace(act.Description+"\n\nFiled by afm for "+chosen(a.d)+".") +
		"\n\n## Acceptance criteria\n\n* " + strings.Join(act.Criteria, "\n* ")
	t, err := c.Create(ctx, tracker.NewTicket{Team: s.cfg.Query.Team, Project: s.cfg.Query.Project, Title: act.Title, Description: desc})
	// A ticket made but reading back otherwise exists all the same: it is
	// kept, and the read-back below judges its criteria.
	if err != nil && (t.Key == "" || !errors.Is(err, tracker.ErrReadBack)) {
		return "", fmt.Errorf("file %q: %w", act.Title, err)
	}
	s.filed(ctx, t.Key)
	subject := cmp.Or(act.From, a.d.Tickets[0])
	s.recordStep(ctx, appliedBody{Decision: a.d.ID, Ticket: subject, By: a.d.AnsweredBy, Step: StepFiled, Action: n,
		Detail: fmt.Sprintf("Filed %s, %q, for decision %d.", t.Key, act.Title, a.d.ID), Filed: t.Key})
	if act.From == "" {
		// One split off another ticket is said by the criteria's move.
		a.changed[subject] = append(a.changed[subject], fmt.Sprintf("A follow-up ticket, %s, was filed for this one.", t.Key))
	} else {
		if err := c.Link(ctx, t.Key, act.From, tracker.LinkRelates); err != nil {
			s.log.Warn("link a ticket a decision filed", "ticket", t.Key, "err", err)
		}
	}
	return t.Key, nil
}

// actionFiled is the ticket action n of decision id filed on an earlier
// try, "" when none was.
func (s *Scheduler) actionFiled(ctx context.Context, id int64, n int) string {
	evs, err := s.d.Decisions.DecisionEvents(ctx, EventDecisionApplied, id)
	if err != nil {
		s.log.Warn("read what applying a decision did", "decision", id, "err", err)
		return ""
	}
	for _, e := range evs {
		var b appliedBody
		if json.Unmarshal([]byte(e.Body), &b) == nil && b.Step == StepFiled && b.Action == n && b.Filed != "" {
			return b.Filed
		}
	}
	return ""
}

// onTicket checks every criterion is on key, word for word once case and
// punctuation are set aside: one that is not cannot be moved off it.
func onTicket(ctx context.Context, g ticketGetter, key string, criteria []string) error {
	t, err := g.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("read %s: %w", key, err)
	}
	items := tracker.CriteriaItems(t.Description)
	for _, c := range criteria {
		if _, err := tracker.FindQuoted(items, c); err != nil {
			return fmt.Errorf("%q is not one of %s's criteria: %w", c, key, err)
		}
	}
	return nil
}

var errCannotRewrite = errors.New("the tracker cannot read and rewrite criteria, so a person must make this change")

// editItems changes key's criteria list in the tracker: its description
// rewritten, or else the tracker's own criteria write. A list that needs no
// change is not written, so a change made by hand passes on any tracker.
func (s *Scheduler) editItems(ctx context.Context, g ticketGetter, key string, edit func([]string) []string) error {
	t, err := g.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("read %s: %w", key, err)
	}
	had := tracker.CriteriaItems(t.Description)
	items := edit(slices.Clone(had))
	// Nothing to change, as after a person made it by hand: no write.
	if slices.Equal(had, items) {
		return nil
	}
	switch w := s.d.Tracker.(type) {
	case tracker.DescriptionWriter:
		err = w.SetDescription(ctx, key, tracker.ReplaceCriteria(t.Description, tracker.FormatItems(items)))
	case tracker.CriteriaWriter:
		err = w.EditCriteria(ctx, key, tracker.CriteriaEdit{Add: without(items, had), Remove: without(had, items)})
	default:
		return errCannotRewrite
	}
	if err != nil {
		return fmt.Errorf("rewrite %s's criteria: %w", key, err)
	}
	return nil
}

// without is the items of list that other does not hold.
func without(list, other []string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(i string) bool { return slices.Contains(other, i) })
}

func addCriteria(items, criteria []string) []string {
	for _, c := range criteria {
		if _, err := tracker.FindQuoted(items, c); err != nil {
			items = append(items, c)
		}
	}
	return items
}

// dropCriteria takes out of items the one each of criteria quotes.
func dropCriteria(items, criteria []string) []string {
	for _, c := range criteria {
		if found, err := tracker.FindQuoted(items, c); err == nil {
			items = slices.DeleteFunc(items, func(i string) bool { return i == found })
		}
	}
	return items
}

// readBack checks the tracker now has the criteria on to and none of them
// on from.
func readBack(ctx context.Context, g ticketGetter, from, to string, criteria []string) error {
	if err := onTicket(ctx, g, to, criteria); err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	if from == "" {
		return nil
	}
	t, err := g.Get(ctx, from)
	if err != nil {
		return fmt.Errorf("read back %s: %w", from, err)
	}
	items := tracker.CriteriaItems(t.Description)
	for _, c := range criteria {
		if left, err := tracker.FindQuoted(items, c); err == nil {
			return fmt.Errorf("read back: %s still has %q", from, left)
		}
	}
	return nil
}

// readCriteria is key's criteria as the tracker has them now.
func (s *Scheduler) readCriteria(ctx context.Context, key string) (string, error) {
	g, ok := s.d.Tracker.(ticketGetter)
	if !ok {
		return "", errors.New("the tracker cannot read tickets")
	}
	t, err := g.Get(ctx, key)
	if err != nil {
		return "", fmt.Errorf("read back %s: %w", key, err)
	}
	return tracker.Criteria(t.Description), nil
}

// unappliedWhy is why d is open again after err, as the decision keeps it.
// The same words as last time mean the failure was reported already.
func unappliedWhy(d store.PersonDecision, err error, byHand string) string {
	return fmt.Sprintf("applying option %d in the tracker failed: %v. Its tickets stay held; answer it again once the tracker is fixed. "+
		"afm does not try it again until then. %s", d.Answer, err, byHand)
}

// reopenUnapplied puts a decision whose tracker changes failed back to its
// person, open with the error, so its tickets stay held and the inbox says
// why.
func (s *Scheduler) reopenUnapplied(ctx context.Context, d store.PersonDecision, err error, byHand string) {
	s.log.Warn("apply a decision's tracker changes; it is open again", "decision", d.ID, "err", err)
	if rerr := s.d.Decisions.ReopenPersonDecision(ctx, d.ID, unappliedWhy(d, err, byHand)); rerr != nil {
		s.log.Warn("reopen a decision whose tracker changes failed", "decision", d.ID, "err", rerr)
	}
}
