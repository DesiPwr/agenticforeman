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
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
)

// RunOptions is everything `afm run` and `afm start` are told. It is the
// API's own type, since `afm start` sends it to the server as it is.
type RunOptions = api.RunOptions

// SelfUpdateOptions is what `afm self-update` is told.
type SelfUpdateOptions struct {
	Current    string
	GitHubRepo string
	Repo       string
	Remote     string
	To         string
	NoUI       bool
	// Server is a server named in servers.toml whose binary is updated,
	// on its channel; empty updates To as before.
	Server string
}

// SelfUpdateFunc installs the newest passing release, reporting to w.
type SelfUpdateFunc func(ctx context.Context, o SelfUpdateOptions, w io.Writer) error

// errUsage marks a command line that cannot run; flag has already said why.
var errUsage = errors.New("usage")

// builderAllowUsage is --builder-allow's help, the same on afm run, afm plan
// and afm project add.
const builderAllowUsage = "a Claude Code tool pattern added to the builder's allowed tools, such as 'Bash(npm *)'; repeat for more. " +
	"Only Bash(...) patterns, never git or a shell; the plan shows them for approval, and the run must give the plan's"

// listFlag collects a flag given more than once. The default is replaced, not
// added to, the first time the flag is set.
type listFlag struct {
	values []string
	set    bool
}

func (l *listFlag) String() string { return strings.Join(l.values, ", ") }

func (l *listFlag) Set(v string) error {
	if !l.set {
		l.values, l.set = nil, true
	}
	l.values = append(l.values, v)
	return nil
}

// parseRun reads the flags of `afm run`, which `afm start` shares; name is
// the command's, for its messages. With --use, the run takes a kept
// project's options, so only the flags given are sent: a default here would
// hide the project's own value.
func parseRun(name string, args []string, stderr io.Writer) (RunOptions, error) {
	o, rest, err := runFlags(name, args, stderr, false)
	if err != nil {
		return RunOptions{}, err
	}
	if o.ProjectName != "" {
		if o, rest, err = runFlags(name, args, io.Discard, true); err != nil {
			return RunOptions{}, err
		}
	}
	if err := checkRun(o, rest, o.ProjectName == "", false); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", name, err)
		return RunOptions{}, errUsage
	}
	return o, nil
}

// or is v, or the zero value when zero is set.
func or[T any](zero bool, v T) T {
	if zero {
		var z T
		return z
	}
	return v
}

// runFlags parses the run flags, with their defaults unless zero is set,
// and returns the arguments after them.
func runFlags(name string, args []string, stderr io.Writer, zero bool) (RunOptions, []string, error) {
	var o RunOptions
	// No default checks here: the server takes the repo's recipe's, or its
	// make lint and make test only where its Makefile has both.
	checks := &listFlag{}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.ProjectName, "use", "", "a project kept with afm project add, whose options fill in the flags not given")
	fs.StringVar(&o.ProjectName, "named-project", "", "the same as --use")
	fs.StringVar(&o.Project, "project", "", "tracker project to build (required without --ticket; with it, the tickets' shared project when none is given)")
	fs.StringVar(&o.Team, "team", "", "tracker team key, such as DEV (required)")
	fs.StringVar(&o.GitHubRepo, "github-repo", "", "GitHub repository as owner/name (required)")
	fs.IntVar(&o.Builders, "builders", 0, "most tickets to build at once; a run starts with one and adds more as tickets wait (0: the kept project's, else the pack's, else 4)")
	fs.IntVar(&o.QA, "qa", 0, "most QA agents at once (0: the kept project's, else the pack's, else 2)")
	fs.IntVar(&o.Reviewers, "reviewers", 0, "most reviewer agents at once (0: the kept project's, else the pack's, else 1)")
	fs.IntVar(&o.MaxAgents, "max-agents", 0, "most agent processes of all roles at once, the architect included (0: the kept project's, else the pack's, else 6)")
	fs.StringVar(&o.ReadyState, "ready-state", or(zero, "Todo"), "tracker state of tickets ready to build")
	fs.StringVar(&o.InProgressState, "in-progress-state", or(zero, "In Progress"), "tracker state while building")
	fs.StringVar(&o.ReviewState, "review-state", or(zero, "In Review"), "tracker state once the pull request is open")
	fs.StringVar(&o.DoneState, "done-state", or(zero, "Done"), "tracker state once the pull request is merged")
	fs.StringVar(&o.Repo, "repo", or(zero, "."), "the operator's clone of the repository")
	fs.StringVar(&o.RepoName, "repo-name", "", "a short name for the repository, such as backend or ui")
	fs.StringVar(&o.RepoDescription, "repo-description", "", "what the repository holds, which the architect routes tickets by")
	fs.StringVar(&o.RepoStack, "repo-stack", "", "what the repository is built with, such as Go and SQLite")
	fs.StringVar(&o.Base, "base", "", "base branch (default: the repo's default branch, as its approved plan recorded it)")
	fs.StringVar(&o.Remote, "remote", or(zero, "origin"), "git remote")
	fs.StringVar(&o.Worktrees, "worktrees", "", "where ticket worktrees go (default ~/.afm/worktrees/<repo>)")
	fs.StringVar(&o.Model, "model", "", "model for agents (default: the CLI's)")
	fs.Var(checks, "check", "a check command the branch must pass; repeat for more "+
		"(default: the pack recipe's checks for the repo, else make lint and make test if the repo's Makefile has both)")
	fs.StringVar(&o.TestCommand, "test-command", or(zero, checkrun.GoTestCommand),
		"the command QA may run to try one test, with {test} and {package} in it (empty: none)")
	fs.DurationVar(&o.TimeCap, "time-cap", or(zero, time.Duration(api.DefaultSettings().TurnTimeout)), "longest one agent turn may run")
	fs.DurationVar(&o.CheckTimeout, "check-timeout", or(zero, 30*time.Minute), "longest one check may run")
	fs.Float64Var(&o.UsageMax, "usage-max", or(zero, api.DefaultSettings().UsageMax), "plan usage (0 to 1) at which no new ticket starts")
	fs.Float64Var(&o.WeeklyCap, "weekly-cap", or(zero, 0.95), "weekly plan usage (0 to 1) at which the run stops once running builds finish")
	fs.IntVar(&o.MaxSandbox, "max-sandbox", or(zero, 4), "live ticket sandboxes allowed at once")
	fs.IntVar(&o.MemoryFloorMB, "memory-floor-mb", or(zero, 1024), "MiB of memory that must stay free after a new sandbox starts")
	fs.IntVar(&o.SandboxMemoryMB, "sandbox-memory-mb", or(zero, 600), "MiB a new sandbox is expected to take")
	fs.Float64Var(&o.LoadCap, "load-cap", 0, "5-minute load average at which no new ticket starts (0: the number of CPUs)")
	fs.Float64Var(&o.CPUIdleFloor, "cpu-idle-floor", 0, cpuIdleFloorUsage)
	fs.IntVar(&o.ReviewRounds, "review-rounds", or(zero, 2), "fix rounds the builder gets in review")
	fs.DurationVar(&o.Poll, "poll", or(zero, time.Minute), "how often to look for ready tickets and merges")
	fs.DurationVar(&o.LeaseIdle, "lease-idle", or(zero, 3*time.Hour), "end a surface lease after this long with no edit under it (0: only when its ticket leaves building)")
	fs.DurationVar(&o.StalledKeep, "stalled-keep", or(zero, 7*24*time.Hour), "keep a stalled ticket's worktree and volumes this long; each run's end reclaims older ones")
	compose := &listFlag{}
	fs.Var(compose, "compose", "a Compose file of the repo's stack, relative to the repo; repeat for more. Each ticket runs its own copy")
	fs.StringVar(&o.SetupService, "setup-service", "", "Compose service whose image runs --setup, inside the ticket's own stack")
	fs.StringVar(&o.Setup, "setup", "", "setup command, such as migrations, run once each ticket's stack is healthy")
	fs.StringVar(&o.StackImage, "stack-image", "", "image of the runner for --stack-check, such as golang:1.25; puts each ticket's services in one network namespace, on localhost, with nothing published")
	stackChecks := &listFlag{}
	fs.Var(stackChecks, "stack-check", "a check command run inside the ticket's stack, in the worktree, where services answer on localhost at their own ports; repeat for more")
	fs.StringVar(&o.StackTestCommand, "stack-test-command", "", "the command builders and QA may run through afm to try one test inside the stack, with {test} and {package} in it")
	fs.BoolVar(&o.StackEgress, "stack-egress", false, "give the stack a route out, such as for module downloads; it can then also reach this machine's own services through the host (default: it reaches only its own services)")
	builderAllow, tickets, withRepo := &listFlag{}, &listFlag{}, &listFlag{}
	fs.Var(withRepo, "with-repo", withRepoUsage)
	fs.Var(builderAllow, "builder-allow", builderAllowUsage)
	fs.Var(tickets, "ticket", "a ticket key to build; repeat for more. The plan must be of exactly these (afm plan --ticket), "+
		"or with --auto-approve-plan one is made")
	fs.StringVar(&o.On, "on", "", "pin each --ticket to this machine, a worker's name or conductor, which then builds every turn of it")
	fs.BoolVar(&o.AllowDevBuild, "allow-dev-build", false, "run from a build that is not a tagged release (development only)")
	fs.BoolVar(&o.AutoApprovePlan, "auto-approve-plan", false, "build without waiting for a person to approve the plan (afm plan --approve); plans first if there is none")
	if err := fs.Parse(args); err != nil {
		return RunOptions{}, nil, errUsage
	}
	o.Checks = checks.values
	o.Compose = compose.values
	o.StackChecks = stackChecks.values
	o.BuilderAllow = builderAllow.values
	var err error
	if o.Tickets, err = api.CleanTickets(tickets.values); err != nil {
		fmt.Fprintf(stderr, "afm %s: %v\n", name, err)
		return RunOptions{}, nil, errUsage
	}
	if o.OtherRepos, err = otherRepos(withRepo.values, o.GitHubRepo); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", name, err)
		return RunOptions{}, nil, errUsage
	}
	// A floor given as 0 turns it off, which leaving it out does not.
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "cpu-idle-floor" {
			return
		}
		o.CPUIdleFloorOff = o.CPUIdleFloor == 0
		if zero {
			o.Given = append(o.Given, "CPUIdleFloorOff")
		}
	})
	if zero {
		// Each flag given is sent even at its zero value, so it holds over
		// the project's.
		fs.Visit(func(f *flag.Flag) { o.Given = append(o.Given, runFlagField(f.Name)) })
	}
	return o, fs.Args(), nil
}

const cpuIdleFloorUsage = "percent of CPU idle under which no new ticket starts, in place of --load-cap " +
	"(0: off; not given: 25 on macOS without a --load-cap, else off)"

// runFlagField is the RunOptions field a run flag sets.
func runFlagField(name string) string {
	switch name {
	case "use", "named-project":
		return "ProjectName"
	case "github-repo":
		return "GitHubRepo"
	case "qa":
		return "QA"
	case "time-cap":
		return "TimeCap"
	case "check":
		return "Checks"
	case "stack-check":
		return "StackChecks"
	case "memory-floor-mb":
		return "MemoryFloorMB"
	case "ticket":
		return "Tickets"
	case "with-repo":
		return "OtherRepos"
	case "sandbox-memory-mb":
		return "SandboxMemoryMB"
	case "cpu-idle-floor":
		return "CPUIdleFloor"
	}
	var b strings.Builder
	for word := range strings.SplitSeq(name, "-") {
		b.WriteString(strings.ToUpper(word[:1]) + word[1:])
	}
	return b.String()
}

// checkRun refuses a command line no run could start from. A run started
// from flags alone (whole) needs the tracker's project, team and GitHub
// repository; one started from a kept project needs none here, as the
// server checks its options once it has the project's; and keeping a
// project needs its GitHub repository. A run of named tickets needs no
// project: the server takes it from the tickets.
func checkRun(o RunOptions, rest []string, whole, keeping bool) error {
	if len(rest) > 0 {
		return fmt.Errorf("unexpected argument %q", rest[0])
	}
	for _, r := range []struct {
		flag, value string
		need        bool
	}{{"--project", o.Project, whole && len(o.Tickets) == 0}, {"--team", o.Team, whole}, {"--github-repo", o.GitHubRepo, whole || keeping}} {
		if r.need && r.value == "" {
			return fmt.Errorf("%s is required", r.flag)
		}
	}
	switch {
	case o.Builders < 0:
		return errors.New("--builders must not be negative")
	case o.QA < 0:
		return errors.New("--qa must not be negative")
	case o.Reviewers < 0:
		return errors.New("--reviewers must not be negative")
	case o.MaxAgents < 0:
		return errors.New("--max-agents must not be negative")
	case o.Poll < 0 || (o.ProjectName == "" && o.Poll == 0):
		return fmt.Errorf("--poll must be more than zero, not %s", o.Poll)
	case o.SetupService != "" && len(o.Compose) == 0:
		return errors.New("--setup-service needs a stack: give its --compose files")
	case o.Setup != "" && o.SetupService == "":
		return errors.New("--setup needs a --setup-service to run in")
	case o.On != "" && keeping:
		return errors.New("--on pins the tickets of one run; a kept project pins none")
	case o.On != "" && len(o.Tickets) == 0:
		return errors.New("--on pins the tickets named with --ticket, and none is named")
	}
	return nil
}

func (a App) selfUpdateCommand(ctx context.Context, args []string) int {
	o := SelfUpdateOptions{Current: a.Version}
	fs := flag.NewFlagSet("afm self-update", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.StringVar(&o.GitHubRepo, "github-repo", "", "GitHub repository as owner/name, where CI is checked (required)")
	fs.StringVar(&o.Repo, "repo", ".", "a clone of afm's repository, where tags are fetched")
	fs.StringVar(&o.Remote, "remote", "origin", "git remote to fetch tags from")
	fs.StringVar(&o.To, "to", "", "where to install afm (default ~/.afm/bin/afm)")
	fs.BoolVar(&o.NoUI, "no-ui", false, "install afm without the web UI, so Node.js and npm are not needed to build it")
	fs.StringVar(&o.Server, "server", "", "update only this server's binary, named in ~/.afm/servers.toml, on its channel (latest or proven)")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if o.GitHubRepo == "" {
		fmt.Fprintln(a.Stderr, "afm self-update: --github-repo is required")
		return exitUsage
	}
	if o.Server != "" && o.To != "" {
		fmt.Fprintln(a.Stderr, "afm self-update: give --server or --to, not both: --server installs into that server's bin in ~/.afm/servers.toml")
		return exitUsage
	}
	if err := a.SelfUpdateFn(ctx, o, a.Stdout); err != nil {
		fmt.Fprintf(a.Stderr, "afm self-update: %v\n", err)
		return exitFailed
	}
	return exitOK
}
