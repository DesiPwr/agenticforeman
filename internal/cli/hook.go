package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// exitBlock is the exit code the Claude CLI reads as "block this": for a
// PreToolUse hook it refuses the tool call.
const exitBlock = 2

// HookLogEnv names the variable holding the file a failed hook call adds
// its error to, which the server logs under the turn's ticket and role.
const HookLogEnv = "AFM_HOOK_LOG"

// HookGrantedEnv names the variable holding the shell command patterns the
// agent's turn was granted, one per line. It is per turn, as each lane's QA
// is granted its own repo's checks, where the hook's flags are the run's.
const HookGrantedEnv = "AFM_HOOK_GRANTED"

// HookEvents are the hook events afm serves, as the hub names them.
func HookEvents() []string {
	return []string{"pre-tool-use", "post-tool-use", "stop", "post-tool-use-failure"}
}

// HookOptions is what `afm hook` is started with. As with the hub, who the
// agent is comes from the store's record of Token, never from a flag.
type HookOptions struct {
	Event string
	Store string
	RunID int64
	Root  string // the agent's worktree, which surface paths are relative to
	Token string
	// TestCommand is the run's one-test command, which the hook holds QA's
	// calls of to its template.
	TestCommand string
	// ReadOnly is the directory holding reference repos' copies, under
	// which the hook refuses every edit; empty when the run has none.
	ReadOnly string
	// GateCommands are the command patterns a pack's gate_tools grant the
	// reviewer, such as "go test *", which the hook lets it run unless a
	// command writes.
	GateCommands []string
	// Granted are the shell command patterns the agent's turn was granted,
	// read from HookGrantedEnv, which the hook holds QA's commands to.
	Granted []string
	// The network mode: a hook of an agent on a worker, decided by
	// the conductor under the worker's lease, as the agent of Role on the
	// lease's Ticket. Credential is the worker's, from CredentialFrom.
	Conductor  string
	Machine    string
	Lease      string
	Role       string
	Ticket     string
	Credential ConductorCredential
}

// Network is whether o is the network mode.
func (o HookOptions) Network() bool { return o.Conductor != "" }

// HookFunc answers one hook call, reading the CLI's input from r and writing
// its decision to w.
type HookFunc func(ctx context.Context, o HookOptions, r io.Reader, w io.Writer) error

func (a App) hookCommand(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprintf(a.Stderr, "afm hook: want an event, one of %v, first\n", HookEvents())
		return exitUsage
	}
	if !slices.Contains(HookEvents(), args[0]) {
		fmt.Fprintf(a.Stderr, "afm hook: unknown event %q, want one of %v\n", args[0], HookEvents())
		return exitUsage
	}
	o := HookOptions{Event: args[0]}
	fs := flag.NewFlagSet("afm hook", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.StringVar(&o.Store, "store", "", "afm's records (default ~/.afm/afm.db)")
	fs.Int64Var(&o.RunID, "run", 0, "the run the agent belongs to; the token must belong to it (required)")
	fs.StringVar(&o.Root, "root", "", "the agent's worktree")
	fs.StringVar(&o.TestCommand, "test-command", "", "the run's one-test command, which QA's calls must fit")
	fs.StringVar(&o.ReadOnly, "read-only", "", "a directory no edit may land in: the reference repos' copies")
	fs.Func("gate-command", "a command pattern the review gate may run, such as \"go test *\" (repeatable)", func(p string) error {
		o.GateCommands = append(o.GateCommands, p)
		return nil
	})
	fs.StringVar(&o.Conductor, "conductor", "", "on a worker: the conductor's address, which decides every hook")
	fs.StringVar(&o.Machine, "machine", "", "on a worker: this machine's name")
	fs.StringVar(&o.Lease, "lease", "", "on a worker: the lease the ticket is held under")
	fs.StringVar(&o.Role, "role", "", "on a worker: the agent's role, builder, qa or reviewer")
	fs.StringVar(&o.Ticket, "ticket", "", "on a worker: the leased ticket")
	if err := fs.Parse(args[1:]); err != nil {
		return exitUsage
	}
	network := o.Conductor != "" || o.Machine != "" || o.Lease != "" || o.Role != "" || o.Ticket != ""
	switch {
	case fs.NArg() > 0:
		fmt.Fprintf(a.Stderr, "afm hook: unexpected arguments %q\n", fs.Args())
		return exitUsage
	case network && (o.Store != "" || o.RunID != 0):
		fmt.Fprintln(a.Stderr, "afm hook: give --store and --run, or --conductor, --machine, --lease, --role and --ticket, not both")
		return a.hookUsage(o.Event)
	case network:
		if code, ok := a.networkHook(&o); !ok {
			return code
		}
	case o.RunID <= 0:
		fmt.Fprintln(a.Stderr, "afm hook: --run is required")
		return exitUsage
	}
	o.Token = a.getenv(HubTokenEnv)
	for p := range strings.SplitSeq(a.getenv(HookGrantedEnv), "\n") {
		if p = strings.TrimSpace(p); p != "" {
			o.Granted = append(o.Granted, p)
		}
	}
	if err := a.HookFn(ctx, o, a.Stdin, a.Stdout); err != nil {
		fmt.Fprintf(a.Stderr, "afm hook %s: %v\n", o.Event, err)
		a.recordHookFailure(o.Event, err)
		// An edit afm could not check is blocked. The message hooks fail
		// open, so a broken hub cannot hold an agent forever; the conductor
		// still checks for open blocking messages after the turn.
		if o.Event == "pre-tool-use" {
			return exitBlock
		}
		return exitFailed
	}
	return exitOK
}

// networkHook checks a hook of an agent on a worker has every network flag
// and the worker's credential, which it adds to o; false with the exit
// code when not.
func (a App) networkHook(o *HookOptions) (int, bool) {
	for _, f := range []struct{ name, v string }{{"--conductor", o.Conductor}, {"--machine", o.Machine}, {"--lease", o.Lease},
		{"--role", o.Role}, {"--ticket", o.Ticket}} {
		if f.v == "" {
			fmt.Fprintf(a.Stderr, "afm hook: %s is required with --conductor, --machine, --lease, --role and --ticket\n", f.name)
			return a.hookUsage(o.Event), false
		}
	}
	cred, err := CredentialFrom(a.getenv, "")
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm hook: %v\n", err)
		return a.hookUsage(o.Event), false
	}
	o.Credential = cred
	return 0, true
}

// hookUsage is the exit code of a worker's hook that could not start: a
// pre-tool-use hook blocks the call, as an edit afm could not check is
// blocked.
func (a App) hookUsage(event string) int {
	if event == "pre-tool-use" {
		return exitBlock
	}
	return exitUsage
}

// recordHookFailure adds a failed hook call's error, on one line, to the
// file HookLogEnv names, if any: the CLI shows a hook's error only to the
// agent, and the server logs this file's lines under the turn's ticket and
// role. A file that cannot be written loses only the record.
func (a App) recordHookFailure(event string, err error) {
	path := a.getenv(HookLogEnv)
	if path == "" {
		return
	}
	f, ferr := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the file afm named for this turn
	if ferr != nil {
		return
	}
	defer func() { _ = f.Close() }()
	line := strings.ReplaceAll(fmt.Sprintf("afm hook %s: %v", event, err), "\n", " ")
	_, _ = fmt.Fprintln(f, line)
}
