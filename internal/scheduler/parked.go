package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// parkedPrefix starts the wait of a ticket an answered decision parked out
// of its run.
const parkedPrefix = "parked by decision "

// ParkedWaits is why a ticket parked by decision id waits, with how a
// person brings it back.
func ParkedWaits(id, runID int64, key string) string {
	return fmt.Sprintf(parkedPrefix+"%d: out of this run until a person brings it back (afm run --continue %d --ticket %s, or afm resume)",
		id, runID, key)
}

// Parked reports whether t is held because an answered decision parked it
// out of its run. Only a person brings it back: afm resume, or
// naming it with afm run --continue <run> --ticket <key>.
func Parked(t store.Ticket) bool {
	return t.State == StateHeld && strings.HasPrefix(t.Waits, parkedPrefix)
}

// unparkEarlierRuns lists t again, carrying its work c, when a decision
// filed in another run parked it in this one: a park never outlives the
// run that filed it, and this run's plan and the tracker's links decide
// its waits. A park applied from another run's decision would otherwise
// leave the ticket with nothing to start it. It reports whether it did.
func (s *Scheduler) unparkEarlierRuns(ctx context.Context, l *loop, t store.Ticket, c *carried) bool {
	if !Parked(t) || s.d.Decisions == nil {
		return false
	}
	var id int64
	if _, err := fmt.Sscanf(strings.TrimPrefix(t.Waits, parkedPrefix), "%d:", &id); err != nil {
		return false
	}
	d, err := s.d.Decisions.PersonDecisionByID(ctx, id)
	if err != nil {
		s.log.Warn("read the decision that parked a ticket", "ticket", t.Key, "decision", id, "err", err)
		return false
	}
	if d.RunID == s.cfg.RunID {
		return false
	}
	// The park left its tracker status as it was, such as In Progress,
	// where it is never listed ready: move it back, as a resume does.
	if st := s.trackerTicket(ctx, t.Key).Status; st != s.cfg.Query.State {
		if err := s.moveTo(ctx, t.Key, s.cfg.Query.State); err != nil {
			s.log.Warn("move a ticket an earlier run's park held back to ready; it stays parked", "ticket", t.Key, "err", err)
			return false
		}
		s.log.Info("moved a ticket an earlier run's park held back to ready", "ticket", t.Key, "was", st)
	}
	t.State, t.Waits = StateQueued, ""
	s.save(ctx, t)
	l.continuing[t.Key] = c
	s.recordStep(ctx, appliedBody{Decision: d.ID, Ticket: t.Key, By: d.AnsweredBy, Step: StepResumed,
		Detail: fmt.Sprintf("Decision %d was filed in run %d, so its park does not hold in run %d; the run's plan and the tracker's links decide its waits.", d.ID, d.RunID, s.cfg.RunID)})
	s.log.Info("a park from another run's decision dropped; listed again", "ticket", t.Key, "decision", d.ID, "filed_in", d.RunID)
	return true
}

// park keeps a ticket held for the decision held, parked out of this run as
// the answer asks, rather than resuming it. Its tracker status is left as
// it is, so nothing lists it ready for this run.
func (s *Scheduler) park(ctx context.Context, l *loop, a *applying, key, reason string) {
	t, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		t = store.Ticket{Key: key}
	case err != nil:
		s.log.Warn("read a ticket to park it", "ticket", key, "err", err)
		return
	}
	t.State, t.Waits = StateHeld, ParkedWaits(a.d.ID, s.cfg.RunID, key)
	s.save(ctx, t)
	l.keepHeld(key)
	detail := "Parked out of this run by the decision"
	if reason != "" {
		detail += ": " + reason
	}
	s.applyStep(ctx, a, key, StepParked, detail+".")
	a.changed[key] = append(a.changed[key], fmt.Sprintf("It was held for the decision and is parked out of run %d; "+
		"it is built again only when a person brings it back (afm run --continue %d --ticket %s, or afm resume).", s.cfg.RunID, s.cfg.RunID, key))
	s.log.Info("parked out of the run by a decision", "ticket", key, "decision", a.d.ID)
}

// OutByPerson reports whether t is out of its run until a person brings
// it back: parked by a decision, or held by an operator's afm hold.
func OutByPerson(t store.Ticket) bool {
	return Parked(t) || OperatorHeld(t)
}

// keepParked keeps a ticket out by a person (see OutByPerson) out of the
// run as it continues, unless a person named it since, which resumes it on
// its work c. It reports whether t was out.
func (s *Scheduler) keepParked(ctx context.Context, l *loop, t store.Ticket, c *carried) bool {
	if !OutByPerson(t) {
		return false
	}
	if !s.bringBack(ctx, t) {
		l.keepHeld(t.Key)
		return true
	}
	l.continuing[t.Key] = c
	return true
}

// bringBackParked resumes, at a poll of the running run, a parked ticket a
// person named since it was parked.
func (s *Scheduler) bringBackParked(ctx context.Context, l *loop, t store.Ticket) {
	if !s.bringBack(ctx, t) {
		return
	}
	l.continuing[t.Key] = &carried{run: s.cfg.RunID, branch: t.Branch, pr: t.PR, session: s.builderSessions(ctx, s.cfg.RunID)[t.Key], attempt: t.Attempts}
	l.touched(t.Key)
	delete(l.seen, t.Key)
	delete(l.left, t.Key)
}

// bringBack resumes the ticket t, out by a person, as afm resume does, when
// a person added it to the run by hand since. It reports whether it did; a
// failure is logged and leaves it out.
func (s *Scheduler) bringBack(ctx context.Context, t store.Ticket) bool {
	by, ok := s.namedSinceParked(ctx, t.Key)
	if !ok || s.d.Decisions == nil {
		return false
	}
	rs := store.Resume{RunID: s.cfg.RunID, TicketKey: t.Key, By: by, Reason: t.Waits,
		Note:    "A person brought this ticket back into the run after it was " + t.Waits + ". Check what it needed is there now, then finish it.",
		Session: s.builderSessions(ctx, s.cfg.RunID)[t.Key]}
	if _, err := ResumeTicket(ctx, s.d.Tracker, resumeKeeper{d: s.d.Decisions, st: s.d.Store}, s.cfg.Query.State, true, t, rs); err != nil {
		s.log.Warn("bring back a parked ticket a person named", "ticket", t.Key, "err", err)
		return false
	}
	s.log.Info("a person brought back a parked ticket", "ticket", t.Key, "by", by)
	return true
}

// namedSinceParked is who added key to the run by hand after its latest
// park or operator's hold, and whether anyone did.
func (s *Scheduler) namedSinceParked(ctx context.Context, key string) (string, bool) {
	evs, err := s.d.Store.ListSubjectEvents(ctx, s.cfg.RunID, key, EventDecisionApplied, EventTicketAdded, EventHeldByOperator)
	if err != nil {
		s.log.Warn("read whether a person named a parked ticket", "ticket", key, "err", err)
		return "", false
	}
	by, named := "", false
	for _, e := range evs {
		var b appliedBody
		switch {
		case e.Kind == EventTicketAdded:
			by, named = e.Body, true
		case e.Kind == EventHeldByOperator:
			by, named = "", false
		case json.Unmarshal([]byte(e.Body), &b) == nil && b.Step == StepParked:
			by, named = "", false
		}
	}
	return by, named
}
