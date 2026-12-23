package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// StateDropped is a ticket out of its run before it was built: closed in
// the tracker, or dropped by an operator with afm drop. The run
// does not wait on it, and it counts as finished, as a closed pull request
// does.
const StateDropped = "dropped"

// Events of a ticket leaving its run. The server writes
// drop_asked on the running run for an operator's afm drop, its body a
// DropAsked; the run carries it out at its next poll and writes
// ticket_dropped, or drop_decision when the ticket has an open pull request
// and afm asks a person instead, or drop_refused when the ticket was past
// queued or held by then. Each names the asked event's ID, so no request is
// carried out twice.
const (
	EventDropAsked    = "drop_asked"
	EventDropped      = "ticket_dropped"
	EventDropDecision = "drop_decision"
	EventDropRefused  = "drop_refused"
)

// DropQuestion starts the question afm puts in the inbox about dropping a
// ticket with an open pull request.
const DropQuestion = "Drop "

const (
	dropOptionDrop = "Drop it from the run; its pull request stays open for a person to close"
	dropOptionKeep = "Keep it in the run"
)

// closedEvery is how many polls apart the run reads the tracker's status of
// its tickets not built: every five minutes at the 30-second poll, so a run
// with many held tickets stays well inside the tracker's rate limits.
const closedEvery = 10

// DropAsked is why a ticket leaves its run: an operator's afm drop, by whom
// and why, or the tracker's closed Status. Asked is the drop_asked event
// carried out, and Decision the decision that asked or chose the drop.
type DropAsked struct {
	By       string `json:"by,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Status   string `json:"status,omitempty"`
	Asked    int64  `json:"asked,omitempty"`
	Decision int64  `json:"decision,omitempty"`
}

// ClosedStatus reports whether a tracker status closes a ticket: the
// pack's done status, or one of the usual done, cancelled or won't do
// names.
func ClosedStatus(status, done string) bool {
	return tracker.Closed(status, done)
}

// ClosedWaits is why a ticket closed in the tracker left its run.
func ClosedWaits(status string) string {
	return fmt.Sprintf("closed in the tracker as %s; the run no longer waits on it", status)
}

// OperatorDroppedWaits is why a ticket an operator dropped left its run.
func OperatorDroppedWaits(by, reason string) string {
	return fmt.Sprintf("dropped by %s: %s", by, reason)
}

// Droppable reports whether an operator's afm drop can take t: queued,
// held or stalled, work the run is not building (a ticket stalled because
// its repo was not in the run could not otherwise be taken out).
func Droppable(t store.Ticket) bool {
	return t.State == StateQueued || t.State == StateHeld || t.State == StateStalled
}

// notBuilt reports whether t is work the run is not building nor waiting
// on a merge of, which a close in the tracker takes out of the run.
func notBuilt(t store.Ticket) bool {
	switch t.State {
	case StateQueued, StateHeld, StateStalled, StateResumed:
		return true
	}
	return false
}

// closedDue says this poll reads the tracker for closed tickets.
func (l *loop) closedDue() bool {
	l.closedPolls++
	if l.closedPolls < closedEvery {
		return false
	}
	l.closedPolls = 0
	return true
}

// syncClosed takes out of the run each ticket it has not built that the
// tracker now has closed (such as one held, then closed as WONT DO). One
// with an open pull request is asked about in the inbox instead. A ticket
// the tracker cannot read is left for the next sync.
func (s *Scheduler) syncClosed(ctx context.Context, l *loop) {
	tickets, err := s.d.Store.ListTickets(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the run's tickets to sync closed ones", "err", err)
		return
	}
	for _, t := range tickets {
		if !notBuilt(t) || l.inflight[t.Key] {
			continue
		}
		tt, err := s.d.Tracker.Get(ctx, t.Key)
		if err != nil {
			s.log.Warn("read the ticket's status in the tracker", "ticket", t.Key, "err", err)
			continue
		}
		if !ClosedStatus(tt.Status, s.cfg.DoneState) {
			continue
		}
		if t.PR != 0 {
			s.askClosed(ctx, t, tt.Status)
			continue
		}
		s.drop(ctx, l, t, ClosedWaits(tt.Status), DropAsked{Status: tt.Status})
	}
}

// askClosed asks once whether to drop a ticket the tracker closed that has
// an open pull request: a person answered keep is not asked again.
func (s *Scheduler) askClosed(ctx context.Context, t store.Ticket, status string) {
	evs, err := s.d.Store.ListSubjectEvents(ctx, s.cfg.RunID, t.Key, EventDropDecision)
	if err != nil {
		s.log.Warn("read whether afm asked about dropping the ticket", "ticket", t.Key, "err", err)
		return
	}
	if len(evs) > 0 {
		return
	}
	s.askDrop(ctx, t, "it was closed in the tracker as "+status, DropAsked{Status: status})
}

// askDrop puts a drop of a ticket with an open pull request to a person, as
// dropping it silently could lose work they still want.
func (s *Scheduler) askDrop(ctx context.Context, t store.Ticket, why string, body DropAsked) {
	if s.d.Decisions == nil {
		s.log.Warn("a ticket to drop has an open pull request and no inbox to ask in; left as it is", "ticket", t.Key, "pr", t.PR)
		return
	}
	d, err := decision.File(ctx, s.d.Decisions, store.PersonDecision{RunID: s.cfg.RunID, Asker: decision.AskerAfm,
		Kind: store.PersonDecisionOperator, Question: fmt.Sprintf("%s%s from run %d? %s, but its pull request #%d is open", DropQuestion, t.Key, s.cfg.RunID, why, t.PR),
		Tickets: []string{t.Key}, Options: []string{dropOptionDrop, dropOptionKeep}, Recommended: 1,
		Reason: "afm drops a ticket by itself only when it has no pull request; this one has work a person may still want"})
	if err != nil {
		s.log.Warn("ask about dropping a ticket with an open pull request; the next sync tries again", "ticket", t.Key, "err", err)
		return
	}
	body.Decision = d.ID
	s.dropEvent(ctx, EventDropDecision, t.Key, body)
	s.log.Info("asked in the inbox whether to drop a ticket with an open pull request", "ticket", t.Key, "pr", t.PR, "decision", d.ID)
}

// drop takes t out of the run, keeping its branch and pull request on
// record. A ticket a person dropped goes back to the tracker's ready state,
// so another run can plan it; one the tracker closed stays as
// the tracker has it.
func (s *Scheduler) drop(ctx context.Context, l *loop, t store.Ticket, why string, body DropAsked) {
	key := t.Key
	l.keepHeld(key)
	l.dropped[key] = true
	for _, m := range []map[string]bool{l.roomWait, l.decisionWaits, l.fixWaits, l.orphans, l.heldWaits} {
		delete(m, key)
	}
	delete(l.waits, key)
	delete(l.awaiting, key)
	delete(l.continuing, key)
	delete(l.builderWaits, key)
	delete(l.stuck, key)
	delete(l.stalls, key)
	delete(l.retries, key)
	delete(l.waiting, key)
	// Off the plan's held list first, so once it reads dropped its
	// planning question is closed too.
	s.unholdDropped(ctx, key, cmp.Or(body.By, "afm"))
	// The event before the state: keptOut counts only an add recorded after
	// it, so a person who adds the ticket again as soon as it reads dropped
	// must find the event already there, or their add is lost for good.
	s.dropEvent(ctx, EventDropped, key, body)
	s.save(ctx, store.Ticket{Key: key, State: StateDropped, Waits: why, Branch: t.Branch, PR: t.PR, Attempts: t.Attempts})
	s.endLeases(ctx, key)
	s.log.Info("dropped from the run", "ticket", key, "why", why)
	s.releaseWriter(ctx, l, key)
	if body.Status == "" {
		s.backToReady(ctx, key)
	}
}

// backToReady moves a ticket the run took out back to the tracker's ready
// state, where any run's plan finds it. A move that fails is logged: the
// ticket is out of the run either way, and a person can move it.
func (s *Scheduler) backToReady(ctx context.Context, key string) {
	if err := s.moveTo(context.WithoutCancel(ctx), key, s.cfg.Query.State); err != nil {
		s.log.Warn("move the dropped ticket back to ready", "ticket", key, "state", s.cfg.Query.State, "err", err)
	}
}

func (s *Scheduler) dropEvent(ctx context.Context, kind, key string, body DropAsked) {
	b, err := json.Marshal(body)
	if err != nil {
		s.log.Warn("encode the ticket's drop", "ticket", key, "err", err)
		return
	}
	s.appendEvent(ctx, store.Event{Kind: kind, Subject: key, Body: string(b)})
}

// takeDrops carries out each operator's afm drop not yet carried out: a
// queued or held ticket leaves the run, one with an open pull request is
// asked about in the inbox, and one past those by now is left as it is.
func (s *Scheduler) takeDrops(ctx context.Context, l *loop) {
	evs, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, EventDropAsked, EventDropped, EventDropDecision, EventDropRefused)
	if err != nil {
		s.log.Warn("read the operator's drops", "err", err)
		return
	}
	for _, e := range evs {
		var h DropAsked
		if json.Unmarshal([]byte(e.Body), &h) != nil {
			continue
		}
		if e.Kind != EventDropAsked {
			l.dropsTaken[h.Asked] = true
			continue
		}
		if l.dropsTaken[e.ID] {
			continue
		}
		l.dropsTaken[e.ID] = true
		h.Asked = e.ID
		s.takeDrop(ctx, l, e.Subject, h)
	}
}

func (s *Scheduler) takeDrop(ctx context.Context, l *loop, key string, h DropAsked) {
	t, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, key)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.log.Warn("read the ticket to drop", "ticket", key, "err", err)
		delete(l.dropsTaken, h.Asked)
		return
	}
	if err != nil || !Droppable(t) || l.inflight[key] {
		s.dropEvent(ctx, EventDropRefused, key, h)
		s.log.Info("an operator's drop found the ticket past queued or held; left as it is", "ticket", key, "state", t.State)
		return
	}
	why := OperatorDroppedWaits(h.By, h.Reason)
	if t.PR != 0 {
		s.askDrop(ctx, t, "it was "+why, h)
		return
	}
	s.drop(ctx, l, t, why, h)
}

// applyDrop drops the ticket of d, answered drop, and reports whether d is
// done with. A ticket building, as when it was resumed before the answer
// came, is left until its build ends, as dropping it would end its leases
// under a running builder whose result then overwrites the drop. One past
// held by then, such as in review, is left as it is.
func (s *Scheduler) applyDrop(ctx context.Context, l *loop, d store.PersonDecision) bool {
	key := d.Tickets[0]
	if l.inflight[key] {
		return false
	}
	t, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, key)
	if err != nil {
		s.log.Warn("read the ticket a decision drops; the next poll tries again", "ticket", key, "decision", d.ID, "err", err)
		return false
	}
	if t.State == StateBuilding {
		return false
	}
	if !notBuilt(t) {
		s.log.Info("a decision's drop found the ticket past held; left as it is", "ticket", key, "decision", d.ID, "state", t.State)
		return true
	}
	s.drop(ctx, l, t, fmt.Sprintf("dropped by %s in decision %d; its pull request #%d is left for a person", d.AnsweredBy, d.ID, t.PR),
		DropAsked{By: d.AnsweredBy, Decision: d.ID, Status: s.askedStatus(ctx, key, d.ID)})
	return true
}

// askedStatus is the tracker's closed status the drop question decisionID
// was asked for, or "" when a person asked for the drop. It is carried into
// the drop so a ticket the tracker closed stays as the tracker has it, and
// is not moved back to ready.
func (s *Scheduler) askedStatus(ctx context.Context, key string, decisionID int64) string {
	evs, err := s.d.Store.ListSubjectEvents(ctx, s.cfg.RunID, key, EventDropDecision)
	if err != nil {
		s.log.Warn("read why afm asked about dropping the ticket", "ticket", key, "decision", decisionID, "err", err)
		return ""
	}
	for _, e := range evs {
		var h DropAsked
		if json.Unmarshal([]byte(e.Body), &h) == nil && h.Decision == decisionID {
			return h.Status
		}
	}
	return ""
}

// dropDecision reports whether d is afm's question on dropping a ticket
// with an open pull request.
func dropDecision(d store.PersonDecision) bool {
	return d.Asker == decision.AskerAfm && strings.HasPrefix(d.Question, DropQuestion) && len(d.Tickets) == 1
}

// applyDrops carries out each answered question on dropping a ticket with
// an open pull request in this run: drop takes it out, keep leaves it as it
// is. Its pull request is left for a person either way.
func (s *Scheduler) applyDrops(ctx context.Context, l *loop) {
	if s.d.Decisions == nil {
		return
	}
	ds, err := s.d.Decisions.RepoUnappliedPersonDecisions(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("list answered decisions on dropping tickets", "err", err)
		return
	}
	for _, d := range ds {
		if !dropDecision(d) || d.RunID != s.cfg.RunID || d.State != store.PersonDecisionAnswered {
			continue
		}
		if d.Answer == 1 && !s.applyDrop(ctx, l, d) {
			continue
		}
		if err := s.d.Decisions.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
			s.log.Warn("mark the decision applied", "decision", d.ID, "err", err)
		}
	}
}
