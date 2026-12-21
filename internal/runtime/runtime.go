// Package runtime is the interface between the conductor and whatever runs an
// agent. The Claude Code CLI (internal/claudecli) is the first runtime; others
// plug in behind the same interface. Each runtime declares what it can do,
// and the conductor falls back where one cannot (docs/design.md, Agent
// runtimes), rather than dropping the rule.
package runtime

import (
	"context"
	"encoding/json"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Agent is who runs a turn, as the conductor named it. An Agent with no Name
// has no hub: no tools, no hooks and no events. Its Role and
// Ticket still say whose turn it was, for the run's usage.
type Agent struct {
	Role   string
	Name   string
	Ticket string // empty for an agent not on one ticket, such as the architect
}

// BuilderFor is the builder agent of one ticket. The scheduler starts it and
// the review gate resumes it, so both must name it the same way.
func BuilderFor(ticket string) Agent {
	return Agent{Role: hub.RoleBuilder, Name: hub.BuilderName(ticket), Ticket: ticket}
}

// ReviewerFor is the review gate's reviewer of one ticket. It has a hub
// name, so it runs under afm's hooks: the reviewer hook decides every shell
// command a pack's gate skill runs, and with no hooks Claude Code's own
// dontAsk refusal would.
func ReviewerFor(ticket string) Agent {
	return Agent{Role: hub.RoleReviewer, Name: hub.RoleReviewer + "-" + ticket, Ticket: ticket}
}

// QAFor is the review gate's QA agent of one ticket. Like the reviewer it
// has a hub name, so it runs under afm's hooks with the hub's tools: the
// pack's test-command hook and stack_test reach it only so. The
// name is the one its output was recorded under while it had none.
func QAFor(ticket string) Agent {
	return Agent{Role: hub.RoleQA, Name: hub.RoleQA + "-" + ticket, Ticket: ticket}
}

// Request is one agent turn. Brief is appended to the runtime's system
// prompt; SessionID is required to resume and ignored to start. Args are
// runtime flags for this turn only. Env is added to the agent's environment
// for this turn, so commands it runs reach the ticket's stack. OnEvent, when
// set, is called with each event the runtime reports, in order, while the
// turn runs. Owner is whose turn it is even when Agent is empty because the
// agent has no hub, so a runtime can say whose process is whose. OnStart,
// when set, is called with the process id of the turn's process once it
// runs, so a restart can find it.
type Request struct {
	Dir       string
	Brief     string
	Prompt    string
	SessionID string
	Args      []string
	Env       []string
	Agent     Agent
	Owner     Agent
	OnEvent   func(Event)
	OnStart   func(pid int)
}

// Result is what a turn produced. Report is nil when the agent did not end
// with a status report. Usage is the highest plan usage seen in the turn;
// Tokens is what the turn used and cost, set even when the turn failed.
type Result struct {
	SessionID string
	Text      string
	Report    *Report
	Usage     float64
	Tokens    Tokens
}

// Tokens is a turn's token use and cost. It is the store's type, so the
// driver records it as the runtime reported it.
type Tokens = store.Tokens

// Report is how an agent says its turn ended.
type Report struct {
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

// Kinds of Event. The hub stores each as "agent_" plus its kind.
const (
	EventSession = "session"  // the runtime named the session
	EventText    = "text"     // the agent wrote text
	EventToolUse = "tool_use" // the agent called a tool
	EventTurnEnd = "turn_end" // the turn ended, with its final text
	// EventToolDenied is a tool call the runtime refused because the
	// turn's allowed tools do not name it, with the tool and its words.
	EventToolDenied = "tool_denied"
)

// Event is one thing a runtime reported during a turn.
type Event struct {
	Kind      string          `json:"kind"`
	SessionID string          `json:"session,omitempty"`
	Tool      string          `json:"tool,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	Text      string          `json:"text,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
}

// Runtime runs agent turns and says what it can do.
type Runtime interface {
	Name() string
	Capabilities() []Capability
	Start(ctx context.Context, req Request) (Result, error)
	Resume(ctx context.Context, req Request) (Result, error)
}
