package cli

import (
	"context"
	"flag"
	"fmt"
	"path/filepath"
	"time"
)

// WorkerRunOptions is what afm worker run is started with (cli.commands
// v2). TokenFile is test-only until per-machine keys land.
type WorkerRunOptions struct {
	Conductor  string
	Name       string
	Slots      int
	Repos      []string
	Connectors []string
	Poll       time.Duration
	Home       string
	Pack       string
	TokenFile  string
}

// WorkerRunFunc runs this machine as a worker until ctx ends. An error
// wrapping ErrConductorRefused is the conductor refusing the machine.
type WorkerRunFunc func(ctx context.Context, o WorkerRunOptions) error

// workerRunCommand does afm worker run.
func (a App) workerRunCommand(ctx context.Context, args []string) int {
	var o WorkerRunOptions
	var repos, connectors listFlag
	fs := flag.NewFlagSet("afm worker run", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.StringVar(&o.Conductor, "conductor", "", "the conductor's address, such as http://10.0.0.1:7070 (required)")
	fs.StringVar(&o.Name, "name", "", "this machine's name, as the conductor approved it (required)")
	fs.IntVar(&o.Slots, "slots", 1, "how many tickets this machine builds at once")
	fs.Var(&repos, "repo", "a repo this machine offers to build, as owner/name (repeat for more)")
	fs.Var(&connectors, "connector", "an MCP connector this machine has, by name (repeat for more)")
	fs.DurationVar(&o.Poll, "poll", 5*time.Second, "how often to ask for work while a slot is free")
	fs.StringVar(&o.Home, "home", "", "where the worktrees go (default ~/.afm/worker)")
	fs.StringVar(&o.Pack, "pack", "", "the pack directory, passed to the loop's background tasks")
	fs.StringVar(&o.TokenFile, "token-file", "", "test-only until worker keys land: the file holding the conductor's token (default ~/.afm/conductor.token)")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	switch {
	case fs.NArg() > 0:
		fmt.Fprintf(a.Stderr, "afm worker run: unexpected arguments %q\n", fs.Args())
		return exitUsage
	case o.Conductor == "":
		fmt.Fprintln(a.Stderr, "afm worker run: --conductor is required")
		return exitUsage
	case o.Name == "":
		fmt.Fprintln(a.Stderr, "afm worker run: --name is required")
		return exitUsage
	}
	o.Repos, o.Connectors = repos.values, connectors.values
	home := a.getenv("HOME")
	if o.Home == "" {
		o.Home = filepath.Join(home, ".afm", "worker")
	}
	if o.TokenFile == "" {
		o.TokenFile = filepath.Join(home, ".afm", "conductor.token")
	}
	if err := a.WorkerRunFn(ctx, o); err != nil {
		fmt.Fprintf(a.Stderr, "afm worker run: %v\n", err)
		return exitFailed
	}
	return exitOK
}
