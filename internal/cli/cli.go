// Package cli is the afm command line. Its operator commands are a thin
// client: each is a call on the local API (afm serve), which does the work.
// Only serve itself, servers (which asks each named server itself), setup,
// self-update (which must work with no server), pack check, version, help,
// the hub and hook processes afm starts for its agents, and worker (a worker
// machine talks to its conductor, not to a local server) run alone.
package cli

import (
	"context"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/release"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
)

// Exit codes follow the usual Unix convention: 2 means the command was misused.
const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
)

const usage = `Usage: afm <command>

Commands that call the local API (start it first with afm serve):
  plan      Plan a project's tickets, show the plan, or approve it (afm plan -h); afm plan overlap classes one overlap
            afm plan contract-wait --release <ticket> <writer> lets a ticket merge without waiting for a contract's writer
  run       Build a project's approved plan and follow it here; Ctrl-C stops it (afm run -h).
            afm run --continue <run> continues a stopped run, or one left with tickets not done, where it was
  start     Start a run in the background; takes afm run's flags
  status    Show a run and its tickets (--tickets for the ticket list)
  stop      Stop a run cleanly
  inbox     Show what needs you: every running run's items, or one run's with --run;
            afm inbox --wait [--since <mark>] waits until every server's feed changes, then prints it and its mark;
            afm inbox made <id> | retry <id> closes, or tries again, a criteria edit afm could not make
  questions Show the questions agents asked
  decide    Answer a decision put to you: afm decide <id> <option> [note];
            afm decide ask <id> asks it in the tracker instead;
            afm decide applied <id> [note] marks an answer you carried out by hand
  approval  Ask a person to approve a ticket's pull request (approval request)
  merge     Re-check a ticket's pull request and merge it once you confirm;
            afm merge --epic <key> --ready merges every ready one in build order;
            afm merge <ticket> --ahead-of-order "<why>" merges one before a ticket it merges after
  resume    Put a held or stalled ticket back in the queue with a note for its builder
  rework    Send a ticket's open pull request back to its builder: afm rework <ticket> "<note>"
  hold      Hold a queued, building or stalled ticket in a running run, stopping its builder: afm hold <ticket> "<reason>"
  drop      Take a queued, held or stalled ticket out of a running run, back to the tracker's ready state: afm drop <ticket> "<reason>"
  repair    Let a repo's tickets stop waiting for its red base's fix, which a person makes: afm repair release <owner/name> "<reason>"
  first     Put tickets of a run first, ahead of the rest for the next free builder: afm first --run <id> <ticket>... [--clear]
  say      Send an agent a message; one to a builder answers its oldest open question
  reply     Answer a question or message an agent sent you: afm reply <message id> "<text>"
  watch     Follow a run's events live
  timeline  Show a ticket's steps and who did each one (--follow to keep printing)
  report    Show a run's morning report and performance (--markdown for a page to paste, --epic for an epic's runs)
  top       Show CPU and memory by ticket and agent, heaviest first
  gc        Remove stalled tickets' leftover worktrees (--dry-run to list them)
  project   Keep named projects and change their settings (list, add, show, settings, set)
  usage-limit  Show the server's plan usage limit; --set 85% sets it, for placement and every run
  logs      Show a run's log lines, a ticket's agent sessions (--ticket) or one's output (--session)
  ui        Open the web UI in your browser, signed in with a one-time link (afm ui <server> for a named one)
  stack    Try a repo's ticket stack: up, setup, checks, then torn down (afm stack try -h)
  intake    Store a requirements document as clauses (afm intake <doc> --epic <key> [--delta-from <v>]; show; list; carry; proposals; approve; dismiss)
  epic      Start an epic from its requirements document: afm epic start <key> <prd>;
            --existing when its tickets exist already (no review, no drafting)

Each of them takes --server <name> to call a server named in ~/.afm/servers.toml;
AFM_SERVER=<name> does the same for a shell. AFM_API_ADDR and AFM_API_TOKEN_FILE
win over the name when they are set.

Commands that run on their own:
  setup     Check and set up a server and its pack, saying what is missing:
            afm setup [--server <name>] [--pack <dir>] [--check]
  serve     Run the local API; --pack <dir> runs it with an organisation's pack, --server <name> as named
  servers   List the named servers: whether each is up, its version and its UI address
  pack      Check a pack: afm pack check --pack <dir>
  worker    Worker machines: run, join, connect, list, approve, decline, set, remove, link, timings
            (afm worker -h)
  self-update  Install the newest release whose CI passed (works with no server);
            --server <name> updates only that server's binary, on its channel (latest or proven)
  hub       Serve the hub's tools to one agent over MCP on stdio (started by afm)
  hook      Answer one Claude CLI hook for an agent (started by the CLI)
  version   Print the afm version
  help      Show this help
`

// App holds what a command needs from its environment, so tests can supply
// their own writers instead of the process's stdout and stderr.
type App struct {
	Version      string
	UI           bool // the binary carries the web UI, which afm version says
	Stdin        io.Reader
	Stdout       io.Writer
	Stderr       io.Writer
	SelfUpdateFn SelfUpdateFunc
	HubFn        HubFunc
	HookFn       HookFunc
	// WorkerRunFn runs afm worker run's loop.
	WorkerRunFn WorkerRunFunc
	ServeFn     ServeFunc
	PackCheckFn PackCheckFunc
	// Connect returns a client of the local API, which every operator
	// command calls: of the server named by --server, or with "" of the one
	// AFM_SERVER names or else the default. It is only called by those
	// commands, so the others run without a server or its token.
	Connect func(server string) (*api.Client, error)
	// ServersFn reads the named servers for afm servers.
	ServersFn ServersFunc
	// SetupFn walks a server's setup for afm setup; StartFn starts a named
	// server in the background once it is set up.
	SetupFn SetupFunc
	StartFn StartFunc
	// uiFn opens a named server's UI after setup starts it; nil does as
	// afm ui does. Tests set it.
	uiFn func(ctx context.Context, server string) int
	// OpenURL opens afm ui's link in the browser; nil, or a failure, prints
	// the link instead.
	OpenURL OpenURLFunc
	// Getenv reads the process environment; nil reads nothing.
	Getenv func(string) string
	// WorkerConnectFn keeps this machine linked to its conductor for afm
	// worker connect.
	WorkerConnectFn WorkerConnectFunc
	// Now is the time, for how long until a plan window resets; nil is the
	// clock.
	Now func() time.Time
	// JoinProber reads this machine for afm worker join's checks; nil reads
	// it through claude, gh and docker. Tests set it.
	JoinProber func(home string) workerjoin.Prober
}

func (a App) now() time.Time {
	if a.Now == nil {
		return time.Now()
	}
	return a.Now()
}

func (a App) getenv(key string) string {
	if a.Getenv == nil {
		return ""
	}
	return a.Getenv(key)
}

// Run executes the command named by args (without the program name) and
// returns the process exit code.
func (a App) Run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.Stderr, usage)
		return exitUsage
	}
	if isAPICommand(args[0]) {
		return a.apiCommand(ctx, "", args[0], args[1:])
	}
	if args[0] == serverFlag || strings.HasPrefix(args[0], serverFlag+"=") {
		return a.serverFirst(ctx, args)
	}
	switch args[0] {
	case "serve":
		return a.serveCommand(ctx, args[1:])
	case "servers":
		return a.serversCommand(ctx, args[1:])
	case "setup":
		return a.setupCommand(ctx, args[1:])
	case "self-update":
		return a.selfUpdateCommand(ctx, args[1:])
	case "pack":
		return a.packCommand(ctx, args[1:])
	case "hub":
		return a.hubCommand(ctx, args[1:])
	case "hook":
		return a.hookCommand(ctx, args[1:])
	case "worker":
		return a.workerCommand(ctx, args[1:])
	case "version":
		ui := release.UINotBuiltIn
		if a.UI {
			ui = release.UIBuiltIn
		}
		fmt.Fprintf(a.Stdout, "afm %s\n%s\n", a.Version, ui)
		return exitOK
	case "help", "-h", "--help":
		fmt.Fprint(a.Stdout, usage)
		return exitOK
	default:
		fmt.Fprintf(a.Stderr, "afm: unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
}

// apiCommands are the commands that call the API, which take --server.
var apiCommands = []string{"plan", "run", "start", "status", "stop", "inbox", "questions", "decide", "approval", "merge", "resume", "rework", "hold", "drop", "repair", "first", "say", "reply",
	"watch", "report", "gc", "top", "project", "logs", "ui", "timeline", "stack", "intake", "epic", "usage-limit"}

func isAPICommand(name string) bool {
	return slices.Contains(apiCommands, name)
}

// serverFirst runs afm --server <name> <command> ...: the server is named
// before an API command rather than among its flags.
func (a App) serverFirst(ctx context.Context, args []string) int {
	n := 1
	if args[0] == serverFlag {
		n = 2
	}
	server, _, err := takeServer(args[:min(n, len(args))])
	if err == nil && (len(args) <= n || !isAPICommand(args[n])) {
		err = fmt.Errorf("%s comes with a command that calls a server, such as afm %s <name> status", serverFlag, serverFlag)
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm: %v\n", err)
		return exitUsage
	}
	return a.apiCommand(ctx, server, args[n], args[n+1:])
}

// VersionFromBuildInfo returns the module version Go stamped into the binary.
// A binary built at a tag reports that tag. Any other build in a git checkout
// reports a pseudo-version (v0.0.0-<time>-<commit>, with +dirty for
// uncommitted changes), and a build with no version stamped reports "devel".
func VersionFromBuildInfo(info *debug.BuildInfo, ok bool) string {
	if !ok || info == nil {
		return "devel"
	}
	v := info.Main.Version
	if v == "" || v == "(devel)" {
		return "devel"
	}
	return v
}
