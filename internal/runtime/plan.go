package runtime

import (
	"fmt"
	"slices"
)

// Capability is one thing a runtime may be able to do for the conductor.
type Capability string

// The capabilities in docs/design.md (Agent runtimes).
const (
	Resume          Capability = "resume"            // resume a session with a new message
	StreamEvents    Capability = "stream_events"     // report tool calls, text and the end of a turn
	HubTools        Capability = "hub_tools"         // connect the agent to the hub's tools
	EditGuard       Capability = "edit_guard"        // block an edit to an unleased surface as it happens
	MidTurnMessages Capability = "mid_turn_messages" // deliver messages between tool calls
	StopGuard       Capability = "stop_guard"        // refuse to finish with a blocking message open
)

// All returns every capability.
func All() []Capability {
	return []Capability{Resume, StreamEvents, HubTools, EditGuard, MidTurnMessages, StopGuard}
}

// Fallback is what the conductor does instead when a runtime lacks a
// capability.
type Fallback string

// The fallbacks docs/design.md documents. A capability not here has none, so
// a role that needs it cannot run on a runtime without it.
const (
	PushCheck          Fallback = "push_check"           // the push check refuses a push touching an unleased surface
	NextPrompt         Fallback = "next_prompt"          // messages wait and go into the next prompt
	ResumeWithReminder Fallback = "resume_with_reminder" // an agent that ends with one open is resumed and reminded
)

var fallbacks = map[Capability]Fallback{
	EditGuard:       PushCheck,
	MidTurnMessages: NextPrompt,
	StopGuard:       ResumeWithReminder,
}

// Plan is how a role's needs are met on one runtime: natively, or by a
// fallback.
type Plan struct {
	fallbacks map[Capability]Fallback
}

// NewPlan checks that every capability in need is either in have or has a
// fallback, and returns the plan. A need that is neither is an error naming
// it.
func NewPlan(have, need []Capability) (Plan, error) {
	p := Plan{fallbacks: map[Capability]Fallback{}}
	for _, c := range need {
		if slices.Contains(have, c) {
			continue
		}
		fb, ok := fallbacks[c]
		if !ok {
			return Plan{}, fmt.Errorf("needs %s, which the runtime lacks and which has no fallback", c)
		}
		p.fallbacks[c] = fb
	}
	return p, nil
}

// Fallback returns the fallback used for c, or "" when the runtime has c or
// it was not needed.
func (p Plan) Fallback(c Capability) Fallback {
	return p.fallbacks[c]
}
