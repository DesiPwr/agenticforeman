package app

import (
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// marker is a moment a ticket entered a step, or, with end set, stopped
// for good.
type marker struct {
	at     time.Time
	step   string
	reason string
	end    string
}

const (
	endMerged = "merged"
	endClosed = "closed"
)

// eventSteps is the step each event kind puts its ticket in. The kinds left
// out (each tool an agent calls, a lease, a sample) change no step.
var eventSteps = map[string]string{
	checkrun.EventStarted:          api.StepChecks,
	checkrun.EventFinished:         api.StepBuild,
	scheduler.EventCIFixRound:      api.StepBuild,
	scheduler.EventChangesRound:    api.StepBuild,
	scheduler.EventStallRetry:      api.StepBuild,
	scheduler.EventResumed:         api.StepBuild,
	scheduler.EventCapacityCleared: api.StepBuild,
	scheduler.EventDecisionApplied: api.StepBuild,
	EventResumeAsked:               api.StepBuild,
	EventQABounced:                 api.StepBuild,
	hub.EventQuestionAnswered:      api.StepBuild,
	decision.EventAnswered:         api.StepBuild,
	github.EventChangesRequested:   api.StepBuild,
	scheduler.EventCIPending:       api.StepCI,
	scheduler.EventCIFailed:        api.StepCI,
	scheduler.EventCIRerun:         api.StepCI,
	scheduler.EventCIRetitle:       api.StepCI,
	scheduler.EventBaseMerged:      api.StepCI,
	scheduler.EventCIPassed:        api.StepApproval,
	EventApprovalRequested:         api.StepApproval,
	EventReviewersAsked:            api.StepApproval,
	EventMarkedReady:               api.StepApproval,
	github.EventApproved:           api.StepMerge,
	scheduler.EventStallHeld:       api.StepHeld,
	scheduler.EventStallSplit:      api.StepHeld,
	scheduler.EventChangesHeld:     api.StepHeld,
	scheduler.EventCIHeld:          api.StepHeld,
	scheduler.EventAwaitsAnswer:    api.StepHeld,
	hub.EventQuestionPassed:        api.StepHeld,
	hub.EventQuestionRaised:        api.StepHeld,
	scheduler.EventStalled:         api.StepStalled,
	scheduler.EventStallAsked:      api.StepStalled,
	scheduler.EventCIStalled:       api.StepStalled,
	scheduler.EventMergeWaiting:    api.StepQueued,
	scheduler.EventCapacityWaiting: api.StepQueued,
	scheduler.EventSlotWaiting:     api.StepQueued,
}

// endKinds are the events that end a ticket's time.
var endKinds = map[string]string{
	github.EventMerged: endMerged, EventOperatorMerged: endMerged, EventMergeNoticed: endMerged, github.EventClosed: endClosed,
}

// sessionSteps is the step an agent session of each role starts.
var sessionSteps = map[string]string{hub.RoleBuilder: api.StepBuild, hub.RoleQA: api.StepQA, hub.RoleReviewer: api.StepReview}

// ticketMarkers are every moment the run's store says a ticket changed
// step, oldest first: its events (evs, the run's events about key), its
// agent sessions starting and its pull request opening. Markers of the
// same moment keep the order recorded.
func ticketMarkers(key string, evs []store.Event, r perfRun) []marker {
	var ms []marker
	for _, e := range evs {
		if m, ok := eventMarker(e); ok {
			ms = append(ms, m)
		}
	}
	for _, s := range r.sessions {
		if step, ok := sessionSteps[s.Role]; ok && s.TicketKey == key {
			ms = append(ms, marker{at: s.CreatedAt, step: step})
		}
	}
	for _, t := range r.tickets {
		if t.Key == key && t.PR != 0 && !t.PROpenedAt.IsZero() {
			ms = append(ms, marker{at: t.PROpenedAt, step: api.StepCI})
		}
	}
	slices.SortStableFunc(ms, func(a, b marker) int { return a.at.Compare(b.at) })
	return ms
}

// eventsByTicket are the run's events about each ticket, oldest first: an
// event is about the ticket named as its subject, and about the one in its
// body unless it is the run's own. It reads every event once, so a run's
// tickets cost one pass over its events rather than one pass each (on a
// large store a pass each kept the server at three cores).
func eventsByTicket(evs []store.Event) map[string][]store.Event {
	out := map[string][]store.Event{}
	for _, e := range evs {
		out[e.Subject] = append(out[e.Subject], e)
		if e.Subject == "run" || !mayNameTicket(e.Body) {
			continue
		}
		if t := readBody(e.Body).Ticket; t != "" && t != e.Subject {
			out[t] = append(out[t], e)
		}
	}
	return out
}

// mayNameTicket is false for a body that is no JSON object, such as a
// ticket_state's bare state, so it is not parsed for nothing.
func mayNameTicket(body string) bool {
	return strings.HasPrefix(strings.TrimSpace(body), "{")
}

// eventMarker is the step one event puts its ticket in, and false for an
// event that changes none.
func eventMarker(e store.Event) (marker, bool) {
	m := marker{at: e.CreatedAt}
	if end, ok := endKinds[e.Kind]; ok {
		m.end = end
		return m, true
	}
	switch e.Kind {
	case scheduler.EventTicketState:
		return stateMarker(m, e.Body)
	case review.EventQAFindings:
		m.step = gateNext(e.Body, api.StepReview)
		return m, true
	case review.EventReviewFindings:
		m.step = gateNext(e.Body, api.StepCI)
		return m, true
	case checkrun.EventFinished:
		// The gate's own check ending leaves it in its checks until QA
		// starts; a builder's run_check ending hands back to its build.
		if readBody(e.Body).By == checkrun.ByGate {
			m.step = api.StepChecks
			return m, true
		}
	}
	step, ok := eventSteps[e.Kind]
	if !ok {
		return m, false
	}
	m.step = step
	switch e.Kind {
	case scheduler.EventStalled:
		m.reason = readBody(e.Body).Reason
	case scheduler.EventCIStalled:
		m.reason = "CI still failed after the fix rounds"
	case scheduler.EventCapacityWaiting, scheduler.EventSlotWaiting:
		m.reason = queuedCapacity
	default:
		if step == api.StepQueued {
			m.reason = queuedPlan
		}
	}
	return m, true
}

// stateMarker reads a ticket_state event: queued (at first, on its plan),
// building or held.
func stateMarker(m marker, state string) (marker, bool) {
	switch state {
	case scheduler.StateQueued:
		m.step, m.reason = api.StepQueued, queuedPlan
	case scheduler.StateBuilding:
		m.step = api.StepBuild
	case scheduler.StateHeld:
		m.step = api.StepHeld
	default:
		return m, false
	}
	return m, true
}

// gateNext is where a QA or review round sends the ticket: back to the
// builder when it found something that must be fixed, else on to next.
func gateNext(body, next string) string {
	for _, f := range readBody(body).Findings {
		if f.Severity == "must-fix" {
			return api.StepBuild
		}
	}
	return next
}
