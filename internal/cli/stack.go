package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/resources"
)

// parseStack reads `afm stack try`, the one stack command.
func (a App) parseStack(args []string) (apiCall, error) {
	if len(args) == 0 || args[0] != "try" {
		fmt.Fprintln(a.Stderr, "Usage: afm stack try [--repo <clone> | --use <project>] [--recipe <name>] [--base main] [--keep]")
		return nil, errUsage
	}
	o, err := a.parseTry(args[1:])
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		return tryStack(ctx, c, o, w)
	}, nil
}

func (a App) parseTry(args []string) (api.TryOptions, error) {
	var o api.TryOptions
	fs := flag.NewFlagSet("afm stack try", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.StringVar(&o.Options.Repo, "repo", "", "the clone of the repository to try (default: the project's with --use, else .)")
	fs.StringVar(&o.ProjectName, "use", "", "a project kept with afm project add, whose repo, pack and stack options the try takes")
	fs.StringVar(&o.Recipe, "recipe", "", "the pack's stack recipe to try, by name (default: the one for --github-repo or the project's)")
	fs.StringVar(&o.Options.GitHubRepo, "github-repo", "", "GitHub repository as owner/name, which picks the pack's recipe")
	fs.StringVar(&o.Options.Pack, "pack", "", "the pack directory whose recipe to use (default: the server's)")
	fs.StringVar(&o.Options.Base, "base", "", "base branch the throwaway worktree starts from (default: the repo's default branch)")
	fs.StringVar(&o.Options.Remote, "remote", "", "git remote (default origin)")
	fs.StringVar(&o.Options.Worktrees, "worktrees", "", "where the throwaway worktree goes (default ~/.afm/worktrees/<repo>)")
	fs.BoolVar(&o.Keep, "keep", false, "leave the stack and worktree up to look at, and print how to reach and remove them")
	compose, stackChecks, checks := &listFlag{}, &listFlag{}, &listFlag{}
	fs.Var(compose, "compose", "a Compose file of the stack, relative to the repo, in place of the recipe's; repeat for more")
	fs.StringVar(&o.Options.SetupService, "setup-service", "", "Compose service whose image runs --setup")
	fs.StringVar(&o.Options.Setup, "setup", "", "setup command, such as migrations, run once the stack is healthy")
	fs.StringVar(&o.Options.StackImage, "stack-image", "", "image of the runner for --stack-check")
	fs.Var(stackChecks, "stack-check", "a check run inside the stack; repeat for more")
	fs.Var(checks, "check", "a plain check run in the worktree; repeat for more (default: the project's)")
	fs.DurationVar(&o.Options.CheckTimeout, "check-timeout", 0, "longest one check may run (default 30m)")
	if err := fs.Parse(args); err != nil {
		return o, errUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(a.Stderr, "afm stack try: unexpected argument %q\n", fs.Arg(0))
		return o, errUsage
	}
	o.Options.Compose, o.Options.StackChecks, o.Options.Checks = compose.values, stackChecks.values, checks.values
	if o.Options.Repo == "" && o.ProjectName == "" {
		o.Options.Repo = "."
	}
	var err error
	if o.Options.Repo, err = absolute(o.Options.Repo); err != nil {
		return o, err
	}
	if o.Options.Worktrees, err = absolute(o.Options.Worktrees); err != nil {
		return o, err
	}
	return o, nil
}

// errTryFailed is a try that ran and did not pass; what failed is printed.
var errTryFailed = errors.New("the stack try did not pass")

// tryStack runs the try on the server, printing each step as it ends. On
// Ctrl-C the call hangs up, and the server tears the stack down.
func tryStack(ctx context.Context, c *api.Client, o api.TryOptions, w io.Writer) error {
	if err := say(w, "Trying the stack of %s.\n", tryTarget(o)); err != nil {
		return err
	}
	res, err := c.TryStack(ctx, o, func(s api.TryStep) {
		if s.Status != api.StepRunning {
			_ = say(w, "  %-40s %-11s %s\n", s.Name, s.Status, s.Took.Round(100*time.Millisecond))
		}
	})
	if ctx.Err() != nil {
		_ = say(w, "Interrupted: afm serve is tearing the stack down.\n")
		return err //nolint:wrapcheck // the client's error says it was interrupted
	}
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call
	}
	return printTry(w, res)
}

func tryTarget(o api.TryOptions) string {
	var parts []string
	if o.ProjectName != "" {
		parts = append(parts, "project "+o.ProjectName)
	}
	if o.Options.Repo != "" {
		parts = append(parts, o.Options.Repo)
	}
	if o.Recipe != "" {
		parts = append(parts, "recipe "+o.Recipe)
	}
	return strings.Join(parts, ", ")
}

// printTry writes a try's peak memory, what failed with its output and
// logs, and how to reach a kept stack.
func printTry(w io.Writer, res api.TryResult) error {
	var b strings.Builder
	if res.Recipe != "" {
		fmt.Fprintf(&b, "Recipe: [stacks.%s]\n", res.Recipe)
	}
	if res.PeakMemory > 0 {
		fmt.Fprintf(&b, "Peak memory: %s\n", resources.FormatBytes(res.PeakMemory))
	}
	if f := res.Failed; f != nil {
		fmt.Fprintf(&b, "\n%s failed. The end of its output:\n%s\n", f.Name, indent(f.Output))
		if f.Logs != "" {
			fmt.Fprintf(&b, "\nService logs:\n%s\n", indent(f.Logs))
		}
	}
	if k := res.Kept; k != nil {
		fmt.Fprintf(&b, "\nKept for you to look at:\n%s\nRemove it with:\n%s\n", indent(strings.Join(k.Reach, "\n")), indent(strings.Join(k.Remove, "\n")))
	}
	switch {
	case res.Interrupted:
		b.WriteString("The try was interrupted.\n")
	case res.Failed != nil:
		fmt.Fprintf(&b, "The stack failed at %s.\n", res.Failed.Name)
	case res.Passed:
		b.WriteString("The stack passed: a run's ticket stacks will start.\n")
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(&b, "Warning: %s\n", w)
	}
	if err := say(w, "%s", b.String()); err != nil {
		return err
	}
	if !res.Passed {
		return errTryFailed
	}
	return nil
}

func indent(s string) string {
	return "    " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n    ")
}
