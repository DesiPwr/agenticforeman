package workerproto

import "encoding/json"

// HubCall is one MCP request an agent on a worker made of the hub, as the
// line it wrote: the conductor answers it as afm hub would over stdio, for
// the agent of Role on the lease's ticket. The agent never names itself;
// the lease and role do.
type HubCall struct {
	Lease string `json:"lease"`
	Role  string `json:"role"`
	Line  string `json:"line"`
}

// Kind is hub_call.
func (*HubCall) Kind() Kind { return KindHubCall }

// HookCall is one hook the Claude CLI ran for an agent on a worker: the
// conductor decides it as afm hook would for an agent of its own, for the
// agent of Role on the lease's ticket. Input is the CLI's hook input as it
// gave it; Root the agent's worktree on the worker; Facts what the worker
// found in that worktree (hub.WorktreeFacts), as the worktree is not on
// the conductor. TestCommand, GateCommands and Granted are the hook's
// settings from the grant and the agent's turn.
type HookCall struct {
	Lease        string          `json:"lease"`
	Role         string          `json:"role"`
	Event        string          `json:"event"`
	Root         string          `json:"root"`
	Input        string          `json:"input"`
	Facts        json.RawMessage `json:"facts,omitempty"`
	TestCommand  string          `json:"test_command,omitempty"`
	GateCommands []string        `json:"gate_commands,omitempty"`
	Granted      []string        `json:"granted,omitempty"`
}

// Kind is hook_call.
func (*HookCall) Kind() Kind { return KindHookCall }

// HookSpec is what a grant's agents' hooks and MCP servers need: the run's
// one-test command QA is held to, the command patterns the pack's
// gate_tools grant the reviewer, and the names of the operator's MCP
// servers the pack's builder_tools belong to, which the machine finds in
// its own owner's Claude config. Only names cross, never a server's
// settings.
type HookSpec struct {
	TestCommand       string   `json:"test_command,omitempty"`
	GateCommands      []string `json:"gate_commands,omitempty"`
	BuilderConnectors []string `json:"builder_connectors,omitempty"`
}

// PushRequest is a worker asking whether it may push a leased ticket's
// branch. It pushes only when the conductor says yes, so a machine whose
// lease was taken back cannot push over the ticket's new holder.
type PushRequest struct {
	Lease  string `json:"lease"`
	Ticket string `json:"ticket"`
	Branch string `json:"branch"`
}

// Kind is push_request.
func (*PushRequest) Kind() Kind { return KindPushRequest }
