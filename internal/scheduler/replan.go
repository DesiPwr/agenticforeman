package scheduler

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Events of a ticket the plan holds for a person being placed again
// operator's afm resume --replan, its body a ReplanAsked; the run writes
// ticket_replanned as it puts the ticket to the architect again, from that
// request or from an answer to the planning question, naming the request
// it carried out so none is carried out twice.
const (
	EventReplanAsked = "replan_asked"
	EventReplanned   = "ticket_replanned"
)

// ReplanAsked is who asked the architect to place a ticket again and with
// what note; Asked is the replan_asked event carried out, and Decision the
// planning question whose answer asked it.
type ReplanAsked struct {
	By       string `json:"by,omitempty"`
	Note     string `json:"note,omitempty"`
	Asked    int64  `json:"asked,omitempty"`
	Decision int64  `json:"decision,omitempty"`
}

// Replanner places a ticket the plan holds for a person, or one out of the
// plan, again, as the architect places a joining ticket, with note in its
// brief. The run's joiner is one.
type Replanner interface {
	Replan(ctx context.Context, t tracker.Ticket, dependsOn, open []string, note string) (Joined, error)
}

// heldDropper saves the run's plan with a held entry dropped.
type heldDropper interface {
	PlanHeldDropped(ctx context.Context, runID int64, body, ticket string) error
}

// takeReplans carries out each operator's afm resume --replan not yet
// carried out. Its open planning question is answered for the operator,
// as the architect places the ticket without one.
func (s *Scheduler) takeReplans(ctx context.Context, l *loop) {
	evs, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, EventReplanAsked, EventReplanned)
	if err != nil {
		s.log.Warn("read the operator's replans", "err", err)
		return
	}
	for _, e := range evs {
		var h ReplanAsked
		if json.Unmarshal([]byte(e.Body), &h) != nil {
			continue
		}
		if e.Kind != EventReplanAsked {
			l.replansTaken[h.Asked] = true
			continue
		}
		if l.replansTaken[e.ID] {
			continue
		}
		l.replansTaken[e.ID] = true
		h.Asked = e.ID
		s.settlePlanQuestions(ctx, e.Subject, "1", "afm resume --replan by "+h.By, h.By)
		s.replan(ctx, l, e.Subject, h.Note, fmt.Sprintf("placed again in the plan: afm resume --replan by %s", h.By), h)
	}
}

// replanning carries out the replans asked and planning questions
// answered since the last poll, and reports whether one is placing a
// ticket again, so the run does not end before it is placed.
func (s *Scheduler) replanning(ctx context.Context, l *loop) bool {
	s.takeReplans(ctx, l)
	s.applyPlanAnswers(ctx, l)
	return len(l.joining) > 0
}

// applyPlanAnswers carries out each answered planning question of the run:
// plan it again has the architect place its ticket with the answer in its
// brief; leave it out keeps it out.
func (s *Scheduler) applyPlanAnswers(ctx context.Context, l *loop) {
	if s.d.Decisions == nil {
		return
	}
	ds, err := s.d.Decisions.RepoUnappliedPersonDecisions(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("list answered planning questions", "err", err)
		return
	}
	for _, d := range ds {
		key, ok := plan.HeldQuestionTicket(d)
		if !ok || d.RunID != s.cfg.RunID || d.State != store.PersonDecisionAnswered {
			continue
		}
		if plan.PlansAgain(d) {
			s.replan(ctx, l, key, plan.AnswerBrief(d), fmt.Sprintf("placed again in the plan: %s answered decision %d", d.AnsweredBy, d.ID),
				ReplanAsked{By: d.AnsweredBy, Decision: d.ID})
		}
		if err := s.d.Decisions.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
			s.log.Warn("mark the planning question applied", "decision", d.ID, "err", err)
		}
	}
}

// replan has the architect place key again, as a join does: its held
// entry goes once it is planned, or it is held again with a new question.
// A ticket already planned, building or joining is left as it is.
func (s *Scheduler) replan(ctx context.Context, l *loop, key, note, why string, body ReplanAsked) {
	rp, ok := s.d.Joiner.(Replanner)
	p := s.planNow()
	switch {
	case !ok || p == nil:
		s.log.Warn("this run cannot place a ticket in its plan again; it stays as it is", "ticket", key)
		return
	case p.Planned(key) || l.inflight[key] || l.joining[key]:
		return
	}
	s.replanEvent(ctx, key, body)
	t := s.trackerTicket(ctx, key)
	delete(l.seen, key)
	delete(l.joinTried, key)
	delete(l.refused, key)
	delete(l.dropped, key)
	l.joining[key] = true
	s.markQueued(ctx, l, key, WaitJoining)
	s.log.Info("placed again in the plan", "ticket", key, "why", why)
	open := s.openPRs(ctx)
	by := l.blockers[key]
	go func() {
		j, err := rp.Replan(ctx, t, by, open, note)
		l.joins <- joinResult{key: key, why: why, joined: j, err: err}
	}()
}

func (s *Scheduler) replanEvent(ctx context.Context, key string, body ReplanAsked) {
	b, err := json.Marshal(body)
	if err != nil {
		s.log.Warn("encode the ticket's replan", "ticket", key, "err", err)
		return
	}
	s.appendEvent(ctx, store.Event{Kind: EventReplanned, Subject: key, Body: string(b)})
}

// settlePlanQuestions answers each open planning question of the run on
// key with option, as by chose it with note, and marks it applied: what
// it asked is settled another way, so it leaves the inbox.
func (s *Scheduler) settlePlanQuestions(ctx context.Context, key, option, note, by string) {
	if s.d.Decisions == nil {
		return
	}
	ds, err := s.d.Decisions.RepoOpenPersonDecisions(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the planning questions on a ticket", "ticket", key, "err", err)
		return
	}
	for _, d := range ds {
		if q, ok := plan.HeldQuestionTicket(d); !ok || q != key || d.RunID != s.cfg.RunID {
			continue
		}
		if _, err := decision.Answer(ctx, s.d.Decisions, d.ID, option, note, by, decision.ViaAfm); err != nil {
			s.log.Warn("answer the planning question", "decision", d.ID, "err", err)
			continue
		}
		if err := s.d.Decisions.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
			s.log.Warn("mark the planning question applied", "decision", d.ID, "err", err)
		}
	}
}

// unholdDropped takes key, dropped from the run, off the plan's held list,
// so adding it again joins it as any new ticket, and settles its open
// planning question (otherwise it stays held after its drop, and adding it
// again does nothing).
func (s *Scheduler) unholdDropped(ctx context.Context, key, by string) {
	p := s.planNow()
	if p == nil {
		return
	}
	out, ok := p.WithoutHeld(key)
	if !ok {
		return
	}
	s.setPlan(out, "", "")
	s.settlePlanQuestions(ctx, key, "2", "dropped from the run by "+by, by)
	d, ok := s.d.Store.(heldDropper)
	if !ok {
		return
	}
	body, err := json.Marshal(out)
	if err == nil {
		err = d.PlanHeldDropped(ctx, s.cfg.RunID, string(body), key)
	}
	if err != nil {
		s.log.Warn("save the plan with a dropped ticket off its held list", "ticket", key, "err", err)
	}
}
