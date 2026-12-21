package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// EventRequestRepaired marks a ticket request of the run the repair on
// start has seen to, so it is repaired once. Its body names the decision.
const EventRequestRepaired = "ticket_request_repaired"

type repairedBody struct {
	Decision int64 `json:"decision_id"`
}

// repairRequests sees once to each ticket request of the run filed by an
// earlier afm. Its requests could be answered "apply" and never filed,
// while their question tickets blocked the requester for good. A question still open now relates to its tickets
// instead; one whose answer is applied is closed and unlinked, and a filing
// the answer lost is made. An answer not yet applied is applied by the
// poll, as any is.
func (s *Scheduler) repairRequests(ctx context.Context) {
	if s.d.Decisions == nil {
		return
	}
	evs, err := s.d.Decisions.ListKindEvents(ctx, s.cfg.RunID, decision.EventRequestFiled)
	if err != nil {
		s.log.Warn("read the run's ticket requests to repair", "err", err)
		return
	}
	for _, e := range evs {
		var r decision.Request
		if json.Unmarshal([]byte(e.Body), &r) != nil || r.Decision == 0 || s.repaired(ctx, r.Decision) {
			continue
		}
		d, err := s.d.Decisions.PersonDecisionByID(ctx, r.Decision)
		if err != nil {
			s.log.Warn("read a ticket request to repair", "decision", r.Decision, "err", err)
			continue
		}
		// One with no question ticket has nothing to repair, so none is
		// recorded: otherwise a repair is logged for each such no-op.
		if d.TrackerKey == "" || !s.repairRequest(ctx, d, r) {
			continue
		}
		body, _ := json.Marshal(repairedBody{Decision: d.ID})
		if _, err := s.d.Store.AppendEvent(ctx, store.Event{RunID: s.cfg.RunID, Kind: EventRequestRepaired, Subject: decision.Subject(d.ID), Body: string(body)}); err != nil {
			s.log.Warn("record a repaired ticket request", "decision", d.ID, "err", err)
		}
	}
}

func (s *Scheduler) repaired(ctx context.Context, id int64) bool {
	evs, err := s.d.Decisions.DecisionEvents(ctx, EventRequestRepaired, id)
	return err != nil || len(evs) > 0
}

// repairRequest repairs one request with a question ticket, reporting
// false when a filing it lost failed, so the next start tries again.
func (s *Scheduler) repairRequest(ctx context.Context, d store.PersonDecision, r decision.Request) bool {
	if d.State != store.PersonDecisionAnswered || d.AppliedAt.IsZero() || d.Answer == decision.RequestAsk {
		s.relateQuestion(ctx, d)
		return true
	}
	applied := r.Ticket
	if d.Answer == decision.RequestApply && filesTicket(r) {
		key, ok := s.lostFiling(ctx, d, r)
		if !ok {
			return false
		}
		if key != "" {
			applied = key
		}
	}
	s.closeQuestion(ctx, d, r.Ticket, applied)
	return true
}

// relateQuestion makes a question still open relate to its tickets rather
// than block them.
func (s *Scheduler) relateQuestion(ctx context.Context, d store.PersonDecision) {
	s.unblockBy(ctx, d)
	c, ok := s.d.Tracker.(creator)
	if !ok {
		return
	}
	for _, key := range d.Tickets {
		if err := c.Link(ctx, d.TrackerKey, key, tracker.LinkRelates); err != nil {
			s.log.Warn("relate a ticket request's question to its ticket", "question", d.TrackerKey, "ticket", key, "err", err)
		}
	}
}

// lostFiling is the ticket an applied request filed: as this afm recorded
// it, or as an older afm said on the requester. When neither says one was,
// the answer was lost, and the ticket is filed now. ok is false when that
// filing fails. A requester whose comments cannot be read is not filed
// again, as afm cannot tell.
func (s *Scheduler) lostFiling(ctx context.Context, d store.PersonDecision, r decision.Request) (string, bool) {
	if key := s.requestFiled(ctx, d.ID); key != "" {
		return key, true
	}
	cl, ok := s.d.Tracker.(tracker.CommentLister)
	if !ok {
		return "", true
	}
	cs, err := cl.Comments(ctx, r.Ticket)
	if err != nil {
		s.log.Warn("read the requester's comments to repair its ticket request", "ticket", r.Ticket, "err", err)
		return "", true
	}
	if key := olderFiled(cs, d.ID); key != "" {
		return key, true
	}
	key, err := s.fileRequested(ctx, d, r)
	if err != nil {
		s.log.Warn("file a ticket request's lost ticket; the next start tries again", "decision", d.ID, "err", err)
		return "", false
	}
	s.log.Info("filed the ticket an applied request lost", "decision", d.ID, "ticket", r.Ticket, "filed", key)
	return key, true
}

// olderFiled is the key an older afm's "afm filed <key>, ..." comment on
// the requester names for decision id, "" when it made none.
func olderFiled(cs []tracker.Comment, id int64) string {
	mark := fmt.Sprintf("(decision %d, ", id)
	for _, c := range cs {
		key, rest, ok := strings.Cut(strings.TrimPrefix(c.Body, "afm filed "), ", ")
		if ok && strings.HasPrefix(c.Body, "afm filed ") && strings.Contains(rest, mark) {
			return key
		}
	}
	return ""
}
