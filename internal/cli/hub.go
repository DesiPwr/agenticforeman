package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
)

// HubTokenEnv names the environment variable that carries an agent's hub
// token. The conductor sets it in the agent's MCP config, which keeps the
// token out of the hub's command line, where any process could read it.
const HubTokenEnv = "AFM_HUB_TOKEN" //nolint:gosec // the variable's name, not a credential

// HubOptions is what `afm hub` is started with. Who the agent is (its role,
// name and ticket) is not here: the hub reads it from the store's record of
// Token, which only the conductor can issue, so an agent that starts its own
// hub cannot choose its role.
type HubOptions struct {
	Store string
	RunID int64
	Token string
	// The network mode: an agent on a worker, whose calls go to
	// the conductor under the worker's lease, as the agent of Role on the
	// lease's ticket. Credential is the worker's, from CredentialFrom.
	Conductor  string
	Machine    string
	Lease      string
	Role       string
	Credential ConductorCredential
	// StackFile is the ticket's stack record on this worker, when its repo
	// has a stack: stack_test is answered here, in that stack.
	StackFile string
}

// Network is whether o is the network mode.
func (o HubOptions) Network() bool { return o.Conductor != "" }

// HubFunc serves the hub's tools over MCP, reading r and writing w.
type HubFunc func(ctx context.Context, o HubOptions, r io.Reader, w io.Writer) error

func (a App) hubCommand(ctx context.Context, args []string) int {
	var o HubOptions
	fs := flag.NewFlagSet("afm hub", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.StringVar(&o.Store, "store", "", "afm's records (default ~/.afm/afm.db)")
	fs.Int64Var(&o.RunID, "run", 0, "the run this hub serves; the token must belong to it (required)")
	fs.StringVar(&o.Conductor, "conductor", "", "on a worker: the conductor's address, which answers every call")
	fs.StringVar(&o.Machine, "machine", "", "on a worker: this machine's name")
	fs.StringVar(&o.Lease, "lease", "", "on a worker: the lease the ticket is held under")
	fs.StringVar(&o.Role, "role", "", "on a worker: the agent's role, builder, qa or reviewer")
	fs.StringVar(&o.StackFile, "stack-file", "", "on a worker: the ticket's stack record, so stack_test runs in the stack here")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	network := o.Conductor != "" || o.Machine != "" || o.Lease != "" || o.Role != "" || o.StackFile != ""
	switch {
	case fs.NArg() > 0:
		fmt.Fprintf(a.Stderr, "afm hub: unexpected arguments %q\n", fs.Args())
		return exitUsage
	case network && (o.Store != "" || o.RunID != 0):
		fmt.Fprintln(a.Stderr, "afm hub: give --store and --run, or --conductor, --machine, --lease and --role, not both")
		return exitUsage
	case network:
		return a.networkHub(ctx, o)
	case o.RunID <= 0:
		fmt.Fprintln(a.Stderr, "afm hub: --run is required")
		return exitUsage
	}
	// A missing token is refused by HubFn, so the refusal is logged in the
	// run like any other.
	o.Token = a.getenv(HubTokenEnv)
	return a.serveHub(ctx, o)
}

// serveHub serves the hub on stdio. Stdout carries the protocol, so
// failures go to stderr only.
func (a App) serveHub(ctx context.Context, o HubOptions) int {
	if err := a.HubFn(ctx, o, a.Stdin, a.Stdout); err != nil {
		fmt.Fprintf(a.Stderr, "afm hub: %v\n", err)
		return exitFailed
	}
	return exitOK
}

// networkHub serves the hub to an agent on a worker, every call answered
// by the conductor, once every network flag and the worker's credential
// are there.
func (a App) networkHub(ctx context.Context, o HubOptions) int {
	for _, f := range []struct{ name, v string }{{"--conductor", o.Conductor}, {"--machine", o.Machine}, {"--lease", o.Lease}, {"--role", o.Role}} {
		if f.v == "" {
			fmt.Fprintf(a.Stderr, "afm hub: %s is required with --conductor, --machine, --lease and --role\n", f.name)
			return exitUsage
		}
	}
	cred, err := CredentialFrom(a.getenv, "")
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm hub: %v\n", err)
		return exitUsage
	}
	o.Credential = cred
	return a.serveHub(ctx, o)
}
