package scheduler

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// parksWords are what a decision option says when it parks a ticket out of
// its run.
var parksWords = regexp.MustCompile(`(?i)\bpark|out of (this |the )?run\b`)

// reparkLegacy parks t as a recorded park does when an answered decision parked it
// out of the run before afm recorded parks, which then only resumed it, as an
// older afm left it. It is that park when the
// last decision step on t resumed it for a decision whose chosen option
// parks it, and nothing since brought it back: no person named or resumed
// it, and no build took it. It returns t as saved.
func (s *Scheduler) reparkLegacy(ctx context.Context, t store.Ticket) store.Ticket {
	if s.d.Decisions == nil || !slices.Contains([]string{StateResumed, StateHeld, StateStalled, StateQueued}, t.State) || OutByPerson(t) {
		return t
	}
	id, ok := s.resumedLastByDecision(ctx, t.Key)
	if !ok || s.resumedByPerson(ctx, t.Key) {
		return t
	}
	d, err := s.d.Decisions.PersonDecisionByID(ctx, id)
	if err != nil {
		s.log.Warn("read the decision that resumed a ticket", "ticket", t.Key, "decision", id, "err", err)
		return t
	}
	// A park never outlives the run that filed it.
	if d.RunID != s.cfg.RunID || d.Answer < 1 || d.Answer > len(d.Options) || !parks(d.Options[d.Answer-1], t.Key, d.Hold) {
		return t
	}
	t.State, t.Waits = StateHeld, ParkedWaits(d.ID, s.cfg.RunID, t.Key)
	s.save(ctx, t)
	body, err := json.Marshal(appliedBody{Decision: d.ID, Ticket: t.Key, By: d.AnsweredBy, Step: StepParked,
		Detail: "Parked out of this run by the decision, answered before afm recorded parks."})
	if err == nil {
		s.appendEvent(ctx, store.Event{Kind: EventDecisionApplied, Subject: t.Key, Body: string(body)})
	}
	s.log.Info("parked out of the run by a decision answered before afm recorded parks", "ticket", t.Key, "decision", d.ID)
	return t
}

// resumedLastByDecision is the decision whose resume of key is the last
// thing that happened to it among decision steps, hand additions, holds and
// builds, and whether there is one.
func (s *Scheduler) resumedLastByDecision(ctx context.Context, key string) (int64, bool) {
	evs, err := s.d.Store.ListSubjectEvents(ctx, s.cfg.RunID, key, EventDecisionApplied, EventTicketAdded, EventHeldByOperator, EventResumed, EventContinued)
	if err != nil {
		s.log.Warn("read how a decision left a ticket", "ticket", key, "err", err)
		return 0, false
	}
	for i := len(evs) - 1; i >= 0; i-- {
		var b appliedBody
		if evs[i].Kind != EventDecisionApplied {
			return 0, false
		}
		if json.Unmarshal([]byte(evs[i].Body), &b) != nil {
			continue
		}
		switch b.Step {
		case StepResumed:
			return b.Decision, true
		case StepParked, StepSentBack:
			return 0, false
		}
	}
	return 0, false
}

// resumedByPerson reports whether a person's afm resume of key in this run
// waits for a build to take it.
func (s *Scheduler) resumedByPerson(ctx context.Context, key string) bool {
	rs, err := s.d.Store.ListResumes(ctx, key)
	if err != nil {
		s.log.Warn("read the ticket's resumes", "ticket", key, "err", err)
		return true
	}
	return slices.ContainsFunc(rs, func(r store.Resume) bool { return r.TakenBy == 0 && r.RunID == s.cfg.RunID && !byDecision(r) })
}

// parks reports whether a decision option parks key out of its run. One
// that names some of the tickets the decision holds parks only those.
func parks(option, key string, hold []string) bool {
	if !parksWords.MatchString(option) {
		return false
	}
	lower := strings.ToLower(option)
	names := func(k string) bool { return strings.Contains(lower, strings.ToLower(k)) }
	return names(key) || !slices.ContainsFunc(hold, names)
}
