package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// HookTarget is who one hook on this machine is for, and its settings:
// the agent of Role on the lease's Ticket, working in Root, with the run's
// one-test command, the gate's command patterns and the turn's granted
// shell commands.
type HookTarget struct {
	Lease, Role, Ticket, Root string
	TestCommand               string
	GateCommands, Granted     []string
}

// RunHook answers one Claude CLI hook of an agent on this machine as afm
// hook answers it on the conductor: the part that needs the worktree is
// done here, and the conductor decides the call from what it found, under
// the machine's lease. It reads the CLI's input from r and
// writes the decision to w.
func RunHook(ctx context.Context, c *Client, t HookTarget, event string, r io.Reader, w io.Writer) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("hook %s: read input: %w", event, err)
	}
	var in hub.HookInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("hook %s: read input: %w", event, err)
	}
	id := hub.Identity{Role: t.Role, Agent: t.Role + "-" + t.Ticket, Ticket: t.Ticket}
	written := func(ctx context.Context) ([]checkoutput.File, error) {
		return checkoutput.Written(ctx, remoteStore{c: c, lease: t.Lease, ticket: t.Ticket}, 0, t.Ticket) //nolint:wrapcheck // it says what it read
	}
	facts, err := json.Marshal(hub.LocalFacts(ctx, id, event, t.Root, in, written))
	if err != nil {
		return fmt.Errorf("hook %s: encode what the worktree holds: %w", event, err)
	}
	out, err := c.Hook(ctx, &workerproto.HookCall{Lease: t.Lease, Role: t.Role, Event: event, Root: t.Root, Input: string(raw),
		Facts: facts, TestCommand: t.TestCommand, GateCommands: t.GateCommands, Granted: t.Granted})
	if event == hub.HookPreToolUse && (err != nil || denies(out)) {
		hub.DropLook(ctx, id, t.Root, in)
	}
	if err != nil {
		return fmt.Errorf("hook %s: %w", event, err)
	}
	if len(out) == 0 {
		return nil
	}
	if _, err := w.Write(append(out, '\n')); err != nil {
		return fmt.Errorf("hook %s: write output: %w", event, err)
	}
	return nil
}

// denies reports whether a pre-tool-use decision refuses the call.
func denies(out []byte) bool {
	var d struct {
		Specific struct {
			Decision string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
	}
	return len(out) > 0 && json.Unmarshal(bytes.TrimSpace(out), &d) == nil && d.Specific.Decision == "deny"
}
