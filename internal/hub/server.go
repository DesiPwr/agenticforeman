// Package hub serves the hub's coordination tools to agents over MCP (the
// Model Context Protocol) on stdio. The conductor starts one server per agent
// and tells it who the agent is; the agent never names itself, so it cannot
// claim another role's tools. Every call, allowed or refused, is written to
// the run's event log.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/testcmd"
)

// Roles an agent can have, from store.HubRoles, which also bounds the tokens
// the conductor may issue. Each role sees only its own tools.
const (
	RoleArchitect = "architect"
	RoleBuilder   = "builder"
	RoleDB        = "db"
	RoleQA        = "qa"
	RoleReviewer  = "reviewer"
)

// BuilderName is the agent name of one ticket's builder. The conductor names
// builders this way, and the hub addresses a ticket's builder by it.
func BuilderName(ticket string) string { return RoleBuilder + "-" + ticket }

// MCPServer is the name the hub's MCP server is configured under, and
// ToolPrefix is how the Claude CLI then names the hub's tools in hook input.
const (
	MCPServer  = "afm"
	ToolPrefix = "mcp__" + MCPServer + "__"
)

// Event kinds the hub writes. EventToolCall records every call; the others
// are requests the conductor acts on.
const (
	EventToolCall      = "tool_call"
	EventReport        = "report"
	EventAskHuman      = "ask_human"
	EventTicketRequest = "ticket_request"
)

// Outcomes of a call, as its event records them.
const (
	OutcomeOK      = "ok"
	OutcomeError   = "error"
	OutcomeRefused = "refused"
)

// errRefused marks a call the caller's role may not make.
var errRefused = errors.New("refused")

// Identity is who the agent behind a server is, as the conductor started it.
// Ticket is empty for an agent not working on one ticket, such as the
// architect.
type Identity struct {
	RunID  int64
	Role   string
	Agent  string
	Ticket string
}

// CallRecord is the body of a tool_call event.
type CallRecord struct {
	Agent   string          `json:"agent"`
	Role    string          `json:"role"`
	Ticket  string          `json:"ticket,omitempty"`
	Tool    string          `json:"tool"`
	Args    json.RawMessage `json:"args,omitempty"`
	Outcome string          `json:"outcome"`
	Detail  string          `json:"detail,omitempty"`
}

// Server is one agent's view of the hub.
type Server struct {
	st      *store.Store
	id      Identity
	testCmd testcmd.Template // QA's one-test command; zero when the run has none
	docker  sandbox.Docker   // runs in-stack tests; nil is the docker CLI
	// admit holds each in-stack test until the check queue admits it; nil
	// runs it at once.
	admit sandbox.Admitter
	// readOnly are directories no edit may land in: reference repos' copies.
	readOnly []string
	// gateCmds are the command patterns a pack's gate_tools grant the
	// reviewer, such as "go test *".
	gateCmds []string
	// granted are the shell command patterns the agent's turn was granted,
	// which the hook holds QA's commands to; nil when not known.
	granted []string
	// wt is the agent's worktree as the hooks read it; nil is the one on
	// this machine.
	wt worktree
	// checkPoll is how often run_check looks for its result (zero: every
	// second), and checkStart how long it waits for the conductor to start
	// the check (zero: 30 seconds).
	checkPoll, checkStart time.Duration
	// checkSlack is how long past a started check's timeout run_check
	// still waits for its result (zero: a minute).
	checkSlack time.Duration
	// checkWaiting, when set, hears each request run_check starts waiting
	// on, once it has filed or found it. Tests use it to act at that point
	// rather than after a sleep; nil in afm.
	checkWaiting func(id int64)
	// keysWait is how long ticket_request waits for the conductor to read
	// the keys a move names (zero: three minutes, as it reads them at its
	// next poll); keysWaiting, when set, hears each ask once it is made.
	keysWait    time.Duration
	keysWaiting func(id int64)
}

// WithTestCommand returns s with the run's one-test command, which the
// pre-tool-use hook holds QA's calls of to the template.
func (s *Server) WithTestCommand(t testcmd.Template) *Server {
	c := *s
	c.testCmd = t
	return &c
}

// WithGateCommands returns s with the command patterns a pack's gate_tools
// grant the reviewer, which the pre-tool-use hook lets it run unless a
// command writes.
func (s *Server) WithGateCommands(patterns []string) *Server {
	c := *s
	c.gateCmds = slices.Clone(patterns)
	return &c
}

// New returns a server for the agent id names. The role must be a known one.
func New(st *store.Store, id Identity) (*Server, error) {
	switch {
	case !slices.Contains(store.HubRoles(), id.Role):
		return nil, fmt.Errorf("hub: unknown role %q, want one of %v", id.Role, store.HubRoles())
	case id.Agent == "":
		return nil, errors.New("hub: an agent name is required")
	case id.RunID <= 0:
		return nil, errors.New("hub: a run id is required")
	}
	return &Server{st: st, id: id}, nil
}

// Tools returns the tools the agent's role may call.
func (s *Server) Tools() []Tool {
	var out []Tool
	for _, t := range tools() {
		if t.allows(s.id.Role) {
			out = append(out, t)
		}
	}
	return out
}

// Call runs one tool and writes the call to the event log. A tool the role
// may not call is refused; a failure is returned as an error result, so the
// agent can read why and carry on.
func (s *Server) Call(ctx context.Context, name string, args json.RawMessage) Result {
	out, err := s.dispatch(ctx, name, args)
	if logErr := s.logCall(ctx, name, args, err); logErr != nil {
		return errorResult(fmt.Errorf("%s: the call could not be logged: %w", name, logErr))
	}
	if err != nil {
		return errorResult(err)
	}
	return jsonResult(out)
}

// logCall writes one tool_call event for a call that ended with err.
func (s *Server) logCall(ctx context.Context, name string, args json.RawMessage, err error) error {
	rec := CallRecord{Agent: s.id.Agent, Role: s.id.Role, Ticket: s.id.Ticket, Tool: name, Outcome: OutcomeOK}
	if len(args) > 0 && json.Valid(args) {
		rec.Args = args
	}
	switch {
	case errors.Is(err, errRefused):
		rec.Outcome, rec.Detail = OutcomeRefused, err.Error()
	case err != nil:
		rec.Outcome, rec.Detail = OutcomeError, err.Error()
	}
	return s.appendEvent(ctx, EventToolCall, name, rec)
}

func (s *Server) dispatch(ctx context.Context, name string, args json.RawMessage) (any, error) {
	all := tools()
	i := slices.IndexFunc(all, func(t Tool) bool { return t.Name == name })
	if i < 0 {
		return nil, fmt.Errorf("%w: unknown tool %q", errRefused, name)
	}
	t := all[i]
	if !t.allows(s.id.Role) {
		return nil, fmt.Errorf("%w: the %s role may not call %s", errRefused, s.id.Role, name)
	}
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	out, err := t.run(ctx, s, args)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}

// appendEvent writes one event whose body is v as JSON.
func (s *Server) appendEvent(ctx context.Context, kind, subject string, v any) error {
	_, err := s.appendEventID(ctx, kind, subject, v)
	return err
}

func jsonBody(kind string, v any) (string, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode %s event: %w", kind, err)
	}
	return string(body), nil
}

// Result is a tool call's result as MCP returns it.
type Result struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError,omitempty"`
}

// Content is one block of a result; the hub only returns text.
type Content struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// Text returns the result's text.
func (r Result) Text() string {
	if len(r.Content) == 0 {
		return ""
	}
	return r.Content[0].Text
}

func errorResult(err error) Result {
	return Result{Content: []Content{{Type: "text", Text: err.Error()}}, IsError: true}
}

func jsonResult(v any) Result {
	b, err := json.Marshal(v)
	if err != nil {
		return errorResult(fmt.Errorf("encode result: %w", err))
	}
	return Result{Content: []Content{{Type: "text", Text: string(b)}}}
}
