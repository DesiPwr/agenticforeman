package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventRequestJudged records how the architect judged a ticket request
// architect's own recommendation. Its body is a JudgedBody, on the asking
// ticket.
const EventRequestJudged = "ticket_request_judged"

// ArchitectBy is who answers a ticket request afm applies without a person.
const ArchitectBy = "the architect"

// JudgedBody is how one ticket request was judged.
type JudgedBody struct {
	Decision    int64  `json:"decision_id"`
	Ticket      string `json:"ticket"`
	Applied     bool   `json:"applied"`
	Kind        string `json:"kind,omitempty"`
	Recommended int    `json:"recommended,omitempty"`
	Reason      string `json:"reason"`
}

// requestJudge reads ticket requests on their content. *plan.Architect is
// one; an architect that is not leaves every request to a person as filed.
type requestJudge interface {
	JudgeRequest(ctx context.Context, rq plan.RequestToJudge) (decision.Judgement, error)
}

// nextJudgement is the oldest open ticket request this run applies that
// the architect has not judged yet.
func (s *Scheduler) nextJudgement(ctx context.Context, l *loop) (request, bool, error) {
	judge, ok := s.d.Architect.(requestJudge)
	if !ok || s.d.Decisions == nil {
		return request{}, false, nil
	}
	open, err := s.d.Decisions.RepoOpenPersonDecisions(ctx, s.cfg.RunID)
	if err != nil {
		return request{}, false, fmt.Errorf("list open ticket requests: %w", err)
	}
	for _, d := range open {
		key := fmt.Sprintf("judge %d", d.ID)
		// One that could not be applied is its person's: judged again, as a
		// later run could, the architect would answer it and fail again.
		if d.Asker != decision.AskerTicketRequest || d.ApplyError != "" || l.tried[key] || !s.appliesDecision(ctx, d) || s.judged(ctx, d) {
			continue
		}
		r, err := decision.RequestOf(ctx, s.d.Decisions, d.ID)
		// FileRequest writes the decision before its request: one read in
		// between is judged on a later pass, not marked tried, or it is
		// never judged and its ticket waits for ever.
		if errors.Is(err, store.ErrNotFound) {
			s.log.Debug("a ticket request to judge is not written yet", "decision", d.ID)
			continue
		}
		if err != nil {
			s.log.Warn("read a ticket request to judge", "decision", d.ID, "err", err)
			l.tried[key] = true
			continue
		}
		rq := plan.RequestToJudge{Request: r.WithFiledKeys(ctx, s.d.Decisions)}
		for _, k := range slices.Concat([]string{r.Ticket}, rq.Request.MoveTo) {
			rq.Tickets = append(rq.Tickets, s.judgedTicket(ctx, l, k))
		}
		var j decision.Judgement
		return request{key: key, what: fmt.Sprintf("%s's ticket request (decision %d)", r.Ticket, d.ID),
			decide: func(ctx context.Context) (plan.Ruling, error) {
				var err error
				j, err = judge.JudgeRequest(ctx, rq)
				return plan.Ruling{Decision: j.Kind, Reason: j.Reason}, err
			},
			after: func(ctx context.Context, _ *loop, ru ruled) { s.judgedRequest(ctx, d, rq.Request, j, ru.err) }}, true, nil
	}
	return request{}, false, nil
}

// judgedTicket is key as the architect reads it: as this run listed it,
// else as the tracker has it now.
func (s *Scheduler) judgedTicket(ctx context.Context, l *loop, key string) plan.Ticket {
	if t := planTicket(l, key); t.Title != "" {
		return t
	}
	if g, ok := s.d.Tracker.(ticketGetter); ok {
		if t, err := g.Get(ctx, key); err == nil {
			return plan.Ticket{Key: t.Key, Title: t.Title, Description: t.Description}
		}
	}
	return plan.Ticket{Key: key}
}

// judged reports whether d was judged already, in its own run. One whose
// events cannot be read counts as judged: judging twice could apply it
// twice.
func (s *Scheduler) judged(ctx context.Context, d store.PersonDecision) bool {
	evs, err := s.d.Decisions.ListKindEvents(ctx, d.RunID, EventRequestJudged)
	if err != nil {
		s.log.Warn("read whether a ticket request was judged", "decision", d.ID, "err", err)
		return true
	}
	return slices.ContainsFunc(evs, func(e store.Event) bool {
		var b JudgedBody
		return json.Unmarshal([]byte(e.Body), &b) == nil && b.Decision == d.ID
	})
}

// judgedRequest acts on the architect's judgement, in conductor code: a
// request it may apply itself is answered for the person, and the next
// poll applies it as any answer; any other keeps the person's decision,
// now recommending the architect's choice with its reason. A turn that
// gave no judgement leaves the decision as filed.
func (s *Scheduler) judgedRequest(ctx context.Context, d store.PersonDecision, r decision.Request, j decision.Judgement, err error) {
	ctx = context.WithoutCancel(ctx)
	b := JudgedBody{Decision: d.ID, Ticket: r.Ticket, Kind: j.Kind, Recommended: j.Recommended}
	if err != nil {
		if errors.Is(err, plan.ErrNoJudgement) {
			b.Reason = "the architect could not judge it, so it stays with a person as filed: " + err.Error()
			s.recordEvent(ctx, r.Ticket, EventRequestJudged, b)
		}
		return
	}
	// The judged event is recorded before the decision changes, so whoever
	// sees the answer or recommendation also sees why. A write
	// that then fails leaves the request judged: judged() reads the event,
	// and judging again could apply it twice. It stays with a person as
	// filed, which is the safe side.
	applies, why := decision.AppliesItself(r, j, s.sameEpic(ctx, r))
	if applies {
		b.Applied, b.Reason = true, fmt.Sprintf("%s: %s", why, j.Reason)
		s.recordEvent(ctx, r.Ticket, EventRequestJudged, b)
		// No note: a note is read into edits, and the request is applied
		// exactly as asked. The reason is kept on the ticket and the event.
		if _, err := decision.Answer(ctx, s.d.Decisions, d.ID, fmt.Sprint(decision.RequestApply), "", ArchitectBy, decision.ViaAfm); err != nil {
			s.log.Warn("apply a ticket request the architect judged", "decision", d.ID, "err", err)
			return
		}
		s.comment(ctx, r.Ticket, fmt.Sprintf("afm applies this ticket's request to %s without asking a person: %s.", r.What(), b.Reason))
		return
	}
	b.Reason = fmt.Sprintf("the architect recommends option %d (%s): %s. %s.", j.Recommended, d.Options[j.Recommended-1], j.Reason, upper(why))
	rec, ok := s.d.Decisions.(recommender)
	if !ok {
		return
	}
	s.recordEvent(ctx, r.Ticket, EventRequestJudged, b)
	if err := rec.RecommendPersonDecision(ctx, d.ID, j.Recommended, b.Reason); err != nil {
		s.log.Warn("give a ticket request the architect's recommendation", "decision", d.ID, "err", err)
	}
}

// recommender replaces an open decision's recommendation. *store.Store is
// one.
type recommender interface {
	RecommendPersonDecision(ctx context.Context, id int64, option int, reason string) error
}

// sameEpic reports whether every ticket r moves its criterion to sits in
// the asking ticket's epic, as the tracker names their parents. A split
// files its ticket under the asking ticket's parent, so it always does.
func (s *Scheduler) sameEpic(ctx context.Context, r decision.Request) bool {
	if len(r.MoveTo) == 0 {
		return true
	}
	epic := s.parentOf(ctx, r.Ticket)
	if epic == "" {
		return false
	}
	for _, k := range r.MoveTo {
		if s.parentOf(ctx, k) != epic {
			return false
		}
	}
	return true
}

// upper is s with its first letter in upper case.
func upper(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
