package cli

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/setup"
)

// SetupOptions are afm setup's: the server to set up, empty for the
// default one, the pack, empty for the server's own, and whether to only
// report. Confirm asks the person before a fix runs; it is nil with Check.
type SetupOptions struct {
	Server  string
	Pack    string
	Check   bool
	Confirm setup.Confirm
}

// SetupFunc walks a server's setup and reports where each need stands.
type SetupFunc func(ctx context.Context, o SetupOptions) (setup.Report, error)

// StartFunc starts the named server in the background and returns once it
// answers.
type StartFunc func(ctx context.Context, server string) error

// stateWords are how each state reads in the report.
var stateWords = map[setup.State]string{setup.Done: "done", setup.Missing: "missing", setup.Fixed: "fixed", setup.Todo: "to-do"}

// setupCommand does `afm setup`: check what a server and its pack need,
// put right what the person agrees to, keep the server's entry in
// servers.toml, and offer to start it. With --check it only reports, and
// exits non-zero when anything is missing, so it can run before afm serve.
func (a App) setupCommand(ctx context.Context, args []string) int {
	var o SetupOptions
	fs := flag.NewFlagSet("afm setup", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.StringVar(&o.Server, "server", "", "the server to set up, as named in ~/.afm/servers.toml; written there if new")
	fs.StringVar(&o.Pack, "pack", "", "the pack directory, holding pack.toml; the server's own when left out")
	fs.BoolVar(&o.Check, "check", false, "only report, changing nothing; exit 1 when anything is missing")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(a.Stderr, "afm setup: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	if a.SetupFn == nil {
		fmt.Fprintln(a.Stderr, "afm setup: no setup to run")
		return exitFailed
	}
	in := bufio.NewReader(a.stdin())
	if !o.Check {
		o.Confirm = func(name, command string) bool {
			return ask(a.Stdout, in, fmt.Sprintf("Run %s to set up %s?", command, name))
		}
	}
	r, err := a.SetupFn(ctx, o)
	if err == nil {
		err = printSetup(a.Stdout, r)
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm setup: %v\n", err)
		return exitFailed
	}
	if r.Missing() > 0 {
		fmt.Fprintln(a.Stdout, "Put the missing items right, then run afm setup again.")
		return exitFailed
	}
	if o.Check {
		return exitOK
	}
	return a.offerStart(ctx, in, r)
}

// offerStart offers to start a named server and open its UI, or says how
// to start the default one.
func (a App) offerStart(ctx context.Context, in *bufio.Reader, r setup.Report) int {
	if r.Server == "" {
		cmd := "afm serve"
		if r.Pack != "" {
			cmd += " --pack " + r.Pack
		}
		fmt.Fprintf(a.Stdout, "Start it with: %s\n", cmd)
		return exitOK
	}
	cmd := "afm serve --server " + r.Server
	if a.StartFn == nil || !ask(a.Stdout, in, fmt.Sprintf("Start %s and open its UI?", cmd)) {
		fmt.Fprintf(a.Stdout, "Start it later with: %s\n", cmd)
		return exitOK
	}
	if err := a.StartFn(ctx, r.Server); err != nil {
		fmt.Fprintf(a.Stderr, "afm setup: start %s: %v\n", r.Server, err)
		return exitFailed
	}
	return a.openUI(ctx, r.Server)
}

// openUI opens the named server's UI as afm ui does.
func (a App) openUI(ctx context.Context, server string) int {
	if a.uiFn != nil {
		return a.uiFn(ctx, server)
	}
	return a.apiCommand(ctx, server, "ui", nil)
}

func (a App) stdin() io.Reader {
	if a.Stdin == nil {
		return strings.NewReader("")
	}
	return a.Stdin
}

// ask puts a yes-or-no question and reads the answer; anything but yes,
// including no answer at all, is no.
func ask(w io.Writer, in *bufio.Reader, question string) bool {
	fmt.Fprintf(w, "%s [y/N] ", question)
	line, _ := in.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	fmt.Fprintln(w)
	return false
}

// printSetup writes the report: one line per item, its fix under it, then
// the counts.
func printSetup(w io.Writer, r setup.Report) error {
	title := "Setup for the default server"
	if r.Server != "" {
		title = "Setup for server " + r.Server
	}
	if r.Pack != "" {
		title += " with pack " + r.Pack
	}
	var b strings.Builder
	fmt.Fprintln(&b, title+":")
	counts := map[setup.State]int{}
	for _, it := range r.Items {
		counts[it.State]++
		fmt.Fprintf(&b, "  %-7s  %s\n", stateWords[it.State], it.Name)
		if it.Fix != "" {
			fmt.Fprintf(&b, "  %-7s  %s\n", "", it.Fix)
		}
	}
	fmt.Fprintf(&b, "%d done, %d fixed, %d missing, %d to-do.\n",
		counts[setup.Done], counts[setup.Fixed], counts[setup.Missing], counts[setup.Todo])
	return say(w, "%s", b.String())
}
