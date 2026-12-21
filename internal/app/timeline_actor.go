package app

import (
	"cmp"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
)

var afmActor = api.Actor{Kind: api.ActorAFM}

// actorOf is who did the step an event adds. Anything afm does on its own,
// such as watching CI or holding a ticket, is afm's.
func actorOf(e eventInfo) api.Actor {
	switch e.kind {
	case eventAgentSession:
		return agentActor(e.subject, hub.RoleBuilder)
	case hub.EventQuestionAnswered, hub.EventQuestionPassed:
		return agentActor(hub.RoleArchitect, hub.RoleArchitect)
	case hub.EventReport, hub.EventContractChangeRequested, scheduler.EventCIFixRound, hub.EventBuilderQuestion:
		return agentActor(cmp.Or(e.body.Agent, hub.BuilderName(e.ticket)), hub.RoleBuilder)
	case hub.EventContractChangeAccepted, hub.EventContractChangeRefused:
		// The surface's owner decides: the DB agent for its own surfaces,
		// the architect for the rest.
		return agentActor(e.body.Agent, hub.RoleArchitect)
	case review.EventQAFindings:
		return api.Actor{Kind: api.ActorAgent, Role: hub.RoleQA}
	case review.EventReviewFindings:
		return api.Actor{Kind: api.ActorAgent, Role: hub.RoleReviewer}
	case scheduler.EventStallRetry, scheduler.EventRequestJudged:
		return api.Actor{Kind: api.ActorAgent, Role: hub.RoleArchitect}
	case github.EventApproved, github.EventChangesRequested:
		// The body ends "by" and the reviewers GitHub named.
		_, by, _ := strings.Cut(e.rawBody, " by ")
		return person(by)
	case EventOperatorMerged:
		// The body is "merged #8 (squash) by naresh as c9"; one recorded
		// before afm named who merged has no " by ".
		_, rest, _ := strings.Cut(e.rawBody, ") by ")
		by, _, _ := strings.Cut(rest, " as ")
		return person(by)
	case github.EventMerged, EventOperatorAnswered:
		return person("")
	case EventMergeNoticed, EventResumeAsked, scheduler.EventResumed, scheduler.EventDecisionApplied, EventQABounced,
		EventReworkAsked, scheduler.EventReworkRefused, EventHeldDismissed:
		return person(e.body.By)
	}
	return afmActor
}

// eventInfo is what actorOf reads of an event.
type eventInfo struct {
	kind, subject, ticket, rawBody string
	body                           eventBody
}

// agentActor is the agent named name, its role read from the name, as the
// conductor names agents (builder-DEV-1), or role when it says none.
func agentActor(name, role string) api.Actor {
	prefix, _, _ := strings.Cut(name, "-")
	switch prefix {
	case hub.RoleArchitect, hub.RoleBuilder, hub.RoleDB, hub.RoleQA, hub.RoleReviewer:
		role = prefix
	}
	return api.Actor{Kind: api.ActorAgent, Role: role, Name: name}
}

func person(name string) api.Actor {
	return api.Actor{Kind: api.ActorPerson, Name: strings.TrimSpace(name)}
}
