package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/worker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// workerParts are the background tasks of afm worker run's loop
// (cli.commands v2): each part of the worker that runs beside the loop,
// such as resource reports, check-ins or self-updates, adds one line
// here.
var workerParts []func(o cli.WorkerRunOptions) worker.Background

// WorkerRun runs this machine as a worker of the conductor o names until
// ctx ends: afm worker run.
func WorkerRun(ctx context.Context, o cli.WorkerRunOptions) error {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	rt, err := claudecli.New(claudecli.Config{TimeCap: time.Duration(api.DefaultSettings().TurnTimeout), UsageMax: 1})
	if err != nil {
		return fmt.Errorf("start the agents' runtime: %w", err)
	}
	afm, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find afm itself, which starts each agent's hub: %w", err)
	}
	return runBuildWorker(ctx, o, rt, afm, os.Getenv, log)
}

// runBuildWorker is WorkerRun on runtime rt, starting each agent's hub
// with the afm at afm.
func runBuildWorker(ctx context.Context, o cli.WorkerRunOptions, rt runtime.Runtime, afm string, getenv func(string) string, log *slog.Logger) error {
	cred, err := cli.CredentialFrom(getenv, o.TokenFile)
	if err != nil {
		return err //nolint:wrapcheck // it says what is missing
	}
	tokenFile, err := filepath.Abs(o.TokenFile)
	if err != nil {
		return fmt.Errorf("find the conductor token file: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find this machine's Claude config: %w", err)
	}
	var bg []worker.Background
	for _, p := range workerParts {
		bg = append(bg, p(o))
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	err = worker.Run(ctx, worker.Config{
		Machine: o.Name, Conductor: o.Conductor, Client: worker.NewClient(o.Conductor, o.Name, cred, nil), Home: o.Home,
		Slots: o.Slots, Repos: o.Repos, Connectors: o.Connectors, Poll: o.Poll, Pack: o.Pack, Runtime: rt,
		Hub: networkHub(afm, o.Conductor, o.Name, tokenFile), Hooks: networkHooks(afm, o.Conductor, o.Name, getenv, home, log),
		Args:       workerAgentArgs,
		Background: bg, Log: log,
	})
	if errors.Is(err, worker.ErrRefused) {
		return fmt.Errorf("%w: %w", cli.ErrConductorRefused, err)
	}
	return err //nolint:wrapcheck // the worker says what failed
}

// networkHub starts an agent's hub as afm hub over the network: the
// conductor answers every call, and the child finds the conductor's
// credential through the file it is told of, never in its arguments.
func networkHub(afm, conductor, machine, tokenFile string) worker.HubCommand {
	return func(lease, role string) (string, []string, map[string]string) {
		return afm, []string{"hub", "--conductor", conductor, "--machine", machine, "--lease", lease, "--role", role},
			map[string]string{cli.ConductorTokenFileEnv: tokenFile}
	}
}

// forwardHub serves the hub's tools to an agent on a worker, each call
// answered by the conductor under the worker's lease, but stack_test,
// which runs here in the ticket's stack when it has one.
func forwardHub(ctx context.Context, o cli.HubOptions, r io.Reader, w io.Writer) error {
	return forwardHubOn(ctx, o, r, w, nil)
}

// forwardHubOn is forwardHub running in-stack tests on d, nil for the
// docker CLI.
func forwardHubOn(ctx context.Context, o cli.HubOptions, r io.Reader, w io.Writer, d sandbox.Docker) error {
	c := worker.NewClient(o.Conductor, o.Machine, o.Credential, nil)
	local := map[string]hub.Local{}
	if o.StackFile != "" && hub.Allowed(o.Role, stackTestTool) {
		local[stackTestTool] = localStackTest(c, o, d)
	}
	return hub.ForwardWith(ctx, r, w, func(ctx context.Context, line []byte) ([]byte, error) { //nolint:wrapcheck // hub says what failed
		return c.Hub(ctx, o.Lease, o.Role, line)
	}, local)
}

const stackTestTool = "stack_test"

// forwardHook answers a hook of an agent on a worker: what needs the
// worktree is done here, and the conductor decides the call under the
// worker's lease, as afm hook decides one of its own agents'.
func forwardHook(ctx context.Context, o cli.HookOptions, r io.Reader, w io.Writer) error {
	c := worker.NewClient(o.Conductor, o.Machine, o.Credential, nil)
	t := worker.HookTarget{Lease: o.Lease, Role: o.Role, Ticket: o.Ticket, Root: o.Root, TestCommand: o.TestCommand,
		GateCommands: o.GateCommands, Granted: o.Granted}
	return worker.RunHook(ctx, c, t, o.Event, r, w) //nolint:wrapcheck // it names the event
}

// networkHooks are a worker's agents' hooks: afm hook over the network,
// with the conductor's credential found through the file the agent's
// environment names, never on the command line, and the operator's MCP
// servers found in this machine's own Claude config.
func networkHooks(afm, conductor, machine string, getenv func(string) string, home string, log *slog.Logger) worker.Hooks {
	return worker.Hooks{
		Command: func(g workerproto.WorkGrant, role, event, root string) string {
			parts := []string{afm, "hook", event, "--conductor", conductor, "--machine", machine, "--lease", g.Lease,
				"--role", role, "--ticket", g.Ticket.Key, "--root", root}
			if g.Hooks.TestCommand != "" {
				parts = append(parts, "--test-command", g.Hooks.TestCommand)
			}
			for _, p := range g.Hooks.GateCommands {
				parts = append(parts, "--gate-command", p)
			}
			for i, p := range parts {
				parts[i] = shellQuote(p)
			}
			return strings.Join(parts, " ")
		},
		GrantedEnv: cli.HookGrantedEnv,
		Servers: func(dir string, names []string) map[string]json.RawMessage {
			found, missing, err := operatorMCPServers(getenv, home, dir, names)
			switch {
			case err != nil:
				log.Warn("read this machine's MCP servers; the agent gets none of them", "err", err)
			case len(missing) > 0:
				log.Warn("the pack needs MCP servers this machine's owner has not added; add them with claude mcp add",
					"servers", missing)
			}
			return found
		},
	}
}

// localStackTest runs an agent's stack_test in the ticket's stack on this
// machine, and records the run on the conductor as the conductor's hub
// records its own.
func localStackTest(c *worker.Client, o cli.HubOptions, d sandbox.Docker) hub.Local {
	return func(ctx context.Context, args json.RawMessage) (any, error) {
		raw, err := os.ReadFile(o.StackFile)
		if err != nil {
			return nil, fmt.Errorf("read the ticket's stack: %w", err)
		}
		var f worker.StackFile
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, fmt.Errorf("read the ticket's stack: %w", err)
		}
		// The test waits for room on this worker in the conductor's check
		// queue, as every in-stack check does.
		rc, err := hub.StackTest(ctx, d, worker.ConductorQueue(c, o.Lease, f.Repo), f.Stack, args, o.Role)
		if err != nil {
			return nil, err //nolint:wrapcheck // the hub says what is wrong
		}
		body, err := json.Marshal(rc)
		if err == nil {
			err = c.Event(ctx, &workerproto.EventReport{Lease: o.Lease, Ticket: f.Ticket, At: time.Now().UTC(),
				Event: sandbox.EventStackCheck, Detail: string(body)})
		}
		if err != nil {
			return nil, fmt.Errorf("record the test on the conductor: %w", err)
		}
		return rc, nil
	}
}
