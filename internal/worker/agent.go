package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// agents runs a leased ticket's agents on the machine's runtime: each turn
// gets the hub's tools through the conductor, and every event of the turn
// goes to the conductor's record, as its own driver records its agents.
// It is the review gate's agent too.
type agents struct {
	rt    runtime.Runtime
	c     *Client
	g     workerproto.WorkGrant
	hub   HubCommand
	erred func(error) // hears a report the conductor refused
	// stackFile is the ticket's stack record, when it has a stack here:
	// its hub answers stack_test on this machine from it.
	stackFile string
	hooks     Hooks
	args      AgentArgs
}

// Hooks give a worker's agents afm's hooks and the operator's MCP servers,
// as the conductor's adapter gives its own.
type Hooks struct {
	// Command is the shell command the CLI runs for a hook event of the
	// agent of role on grant g's ticket, working in root: afm hook,
	// decided by the conductor under g's lease.
	Command func(g workerproto.WorkGrant, role, event, root string) string
	// GrantedEnv names the variable the hook reads the turn's granted shell
	// commands from.
	GrantedEnv string
	// Servers finds the operator's own MCP servers named, as Claude Code
	// would load them in dir, from this machine's own Claude config; names
	// not found are left out. Nil finds none.
	Servers func(dir string, names []string) map[string]json.RawMessage
}

// Start runs a new agent's first turn.
func (a *agents) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	return a.turn(ctx, req, a.rt.Start)
}

// Resume runs the next turn of an agent's session.
func (a *agents) Resume(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	return a.turn(ctx, req, a.rt.Resume)
}

func (a *agents) turn(ctx context.Context, req runtime.Request, run func(context.Context, runtime.Request) (runtime.Result, error)) (runtime.Result, error) {
	if req.Agent.Role == hub.RoleBuilder {
		req.Args = append(slices.Clone(a.args.Builder), req.Args...)
	}
	if req.Agent.Name != "" {
		dir, err := os.MkdirTemp("", "afm-worker-agent-")
		if err != nil {
			return runtime.Result{}, fmt.Errorf("agent %s: %w", req.Agent.Name, err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		args, env, err := a.hubArgs(dir, req.Dir, req.Agent.Role)
		if err != nil {
			return runtime.Result{}, fmt.Errorf("agent %s: %w", req.Agent.Name, err)
		}
		if granted := claudecli.GrantedPatterns(req.Args); a.hooks.GrantedEnv != "" && len(granted) > 0 {
			env = append(env, a.hooks.GrantedEnv+"="+strings.Join(granted, "\n"))
		}
		req.Args = append(append([]string{}, req.Args...), args...)
		req.Env = append(append([]string{}, req.Env...), env...)
	}
	req.OnEvent = a.forward(ctx, req.Agent, req.SessionID, req.OnEvent)
	return run(ctx, req) //nolint:wrapcheck // the runtime says what failed
}

// hubArgs writes the agent's MCP config and hook settings into dir, as the
// conductor's adapter does: afm's hub reached through the conductor, the
// operator's servers its role's pack tools belong to, found in this
// machine's own config, and afm's hooks, decided by the conductor, for an
// agent working in root. It returns the flags that load them and the
// variables the hooks need, which name the conductor's credential file but
// never hold it.
func (a *agents) hubArgs(dir, root, role string) ([]string, []string, error) {
	command, args, env := a.hub(a.g.Lease, role)
	if a.stackFile != "" {
		args = append(slices.Clone(args), "--stack-file", a.stackFile)
	}
	type server struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	}
	mcp, err := json.Marshal(map[string]map[string]server{"mcpServers": {hub.MCPServer: {Command: command, Args: args, Env: env}}})
	if err != nil {
		return nil, nil, fmt.Errorf("encode the hub's MCP config: %w", err)
	}
	servers := a.serversFor(root, role)
	if len(servers) > 0 {
		if mcp, err = claudecli.WithServers(mcp, servers); err != nil {
			return nil, nil, err //nolint:wrapcheck // it says what failed
		}
	}
	files := map[string][]byte{"mcp.json": mcp}
	flags := []string{"--mcp-config", filepath.Join(dir, "mcp.json"), "--strict-mcp-config"}
	if a.hooks.Command != nil {
		settings, err := claudecli.HookSettings(func(event, root string) string {
			return a.hooks.Command(a.g, role, event, root)
		}, root, len(servers) > 0)
		if err != nil {
			return nil, nil, err //nolint:wrapcheck // it says what failed
		}
		files["settings.json"] = settings
		flags = append(flags, "--settings", filepath.Join(dir, "settings.json"))
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			return nil, nil, fmt.Errorf("write %s: %w", name, err)
		}
	}
	var vars []string
	for k, v := range env {
		vars = append(vars, k+"="+v)
	}
	slices.Sort(vars)
	return flags, vars, nil
}

// serversFor are the operator's MCP servers an agent of role gets, found
// on this machine: a builder those its pack's builder_tools belong to, the
// reviewer those the review needs, and every other role none.
func (a *agents) serversFor(root, role string) map[string]json.RawMessage {
	var names []string
	switch role {
	case hub.RoleBuilder:
		names = a.g.Hooks.BuilderConnectors
	case hub.RoleReviewer:
		names = a.g.Gate.Connectors
	}
	if len(names) == 0 || a.hooks.Servers == nil {
		return nil
	}
	return a.hooks.Servers(root, names)
}

// agentEvent is an agent's event as the conductor's driver records it.
type agentEvent struct {
	Agent  string `json:"agent"`
	Ticket string `json:"ticket,omitempty"`
	runtime.Event
}

// forward sends each event of a's turn to the conductor, under the session
// it came from, then hands it to next.
func (a *agents) forward(ctx context.Context, ag runtime.Agent, session string, next func(runtime.Event)) func(runtime.Event) {
	if ag.Name == "" {
		ag = runtime.Agent{Role: ag.Role, Name: ag.Role + "-" + a.g.Ticket.Key, Ticket: a.g.Ticket.Key}
	}
	return func(ev runtime.Event) {
		if ev.Kind == runtime.EventSession && ev.SessionID != "" {
			session = ev.SessionID
		}
		body, err := json.Marshal(agentEvent{Agent: ag.Name, Ticket: ag.Ticket, Event: ev})
		if err == nil {
			err = a.c.Event(context.WithoutCancel(ctx), &workerproto.EventReport{Lease: a.g.Lease, Ticket: a.g.Ticket.Key,
				At: time.Now().UTC(), Event: "agent_" + ev.Kind, Detail: string(body), Session: session})
		}
		if err != nil && a.erred != nil {
			a.erred(err)
		}
		if next != nil {
			next(ev)
		}
	}
}
