package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// What afm plan does.
const (
	PlanMake    = api.PlanMake
	PlanShow    = api.PlanShow
	PlanApprove = api.PlanApprove
)

// PlanOptions is what `afm plan` is told. It is the API's own type, since
// the command sends it to the server as it is.
type PlanOptions = api.PlanOptions

// parsePlan reads `afm plan`, whose one call makes, shows or approves the
// plan on the server.
func (a App) parsePlan(args []string) (apiCall, error) {
	return withKept(a, args, a.planOptions, func(o PlanOptions) named { return named{o.ProjectName, o.GitHubRepo, o.Repo} }, planCall)
}

// planOptions are what afm plan's args tell it, flag errors said on stderr.
func (a App) planOptions(args []string, stderr io.Writer) (PlanOptions, error) {
	o, err := parsePlanFlags(args, stderr)
	if err != nil {
		return PlanOptions{}, err
	}
	o.By, o.Version = a.getenv("USER"), a.Version
	// The server runs elsewhere, so the repo is made absolute here.
	if o.Repo, err = absolute(o.Repo); err != nil {
		return PlanOptions{}, err
	}
	return o, nil
}

// planCall sends o to the server and prints the plan it answers with.
func planCall(o PlanOptions) apiCall {
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		p, err := c.Plan(ctx, o)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return say(w, "%s", p.Text)
	}
}

func parsePlanFlags(args []string, stderr io.Writer) (PlanOptions, error) {
	var o PlanOptions
	var show, approve bool
	fs := flag.NewFlagSet("afm plan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.ProjectName, "use", "", useUsage)
	fs.StringVar(&o.ProjectName, "named-project", "", "the same as --use")
	fs.BoolVar(&show, "show", false, "print the project's latest plan")
	fs.BoolVar(&approve, "approve", false, "approve the project's latest plan, which starts its run on the server unless it was made with --approve-only")
	fs.StringVar(&o.Project, "project", "", "tracker project to plan, show or approve (required without a kept project or --ticket; a kept project is --use; "+
		"with --ticket, the tickets' shared project when none is given)")
	fs.StringVar(&o.Team, "team", "", "tracker team key, such as DEV (required to make a plan without a kept project)")
	fs.StringVar(&o.GitHubRepo, "github-repo", "", "GitHub repository as owner/name (required without a kept project)")
	fs.StringVar(&o.ReadyState, "ready-state", "Todo", "tracker state of tickets to plan")
	repos := &listFlag{}
	fs.Var(repos, "repo", "the operator's clone of the repository, where .afm/surfaces/ keeps the surface maps (default .); "+
		"or one of the run's repos as owner/name=dir, repeated for each: the one --github-repo names, else the first, is the run's own")
	fs.StringVar(&o.Base, "base", "", "base branch of the run's own repo, recorded with the plan (default: the repo's default branch)")
	fs.StringVar(&o.Model, "model", "", "model for the architect (default: the CLI's)")
	fs.DurationVar(&o.TimeCap, "time-cap", api.DefaultPlanTimeCap, "longest one architect turn may run")
	fs.Float64Var(&o.UsageMax, "usage-max", api.DefaultSettings().UsageMax, "plan usage (0 to 1) at which the architect stops")
	builderAllow, tickets, withRepo, checks := &listFlag{}, &listFlag{}, &listFlag{}, &listFlag{}
	fs.Var(withRepo, "with-repo", withRepoUsage)
	fs.Var(checks, "check", "a check command the run's own repo must pass, recorded with the plan for its run; repeat for more "+
		"(default: a kept project's, else the pack recipe's, else make lint and make test)")
	fs.Var(builderAllow, "builder-allow", builderAllowUsage)
	fs.Var(tickets, "ticket", "a ticket key to plan, in any project the tracker can read; repeat for more. "+
		"Without it, every ready ticket in --project is planned")
	var run planRun
	fs.IntVar(&run.builders, "builders", 0, "most tickets the run builds at once, once the plan is approved (0: the kept project's, else the pack's, else 4)")
	fs.Float64Var(&run.weeklyCap, "weekly-cap", 0.95, "weekly plan usage (0 to 1) at which the run stops once running builds finish")
	fs.BoolVar(&o.ApproveOnly, "approve-only", false, "approving the plan only approves it; afm run starts its run (default: approving starts it on the server)")
	var withSplit, withoutSplit bool
	fs.BoolVar(&withSplit, "with-split", false, "with --approve: split out the foundation ticket the plan proposes, filing it and planning it first")
	fs.BoolVar(&withoutSplit, "without-split", false, "with --approve: approve the plan as planned, declining the foundation it proposes")
	if err := fs.Parse(args); err != nil {
		return PlanOptions{}, errUsage
	}
	run.given = map[string]bool{}
	fs.Visit(func(f *flag.Flag) { run.given[f.Name] = true })
	// A state given is planned from whatever the server's pack names.
	o.ReadyStateGiven = run.given["ready-state"]
	o.Run, o.RunGiven = run.options(o.ProjectName)
	if len(checks.values) > 0 {
		o.Run.Checks = checks.values
		if o.ProjectName != "" {
			o.RunGiven = append(o.RunGiven, "Checks")
		}
	}
	o.BuilderAllow = builderAllow.values
	var err error
	if o.Tickets, err = api.CleanTickets(tickets.values); err != nil {
		fmt.Fprintf(stderr, "afm plan: %v\n", err)
		return PlanOptions{}, errUsage
	}
	if err := planRepoFlags(&o, repos.values, withRepo.values); err != nil {
		fmt.Fprintf(stderr, "afm plan: %v\n", err)
		return PlanOptions{}, errUsage
	}
	if o.ProjectName != "" {
		// The project's own values must not be hidden by these defaults.
		given := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
		if !given["ready-state"] {
			o.ReadyState = ""
		}
	}
	if err := checkPlan(&o, show, approve, fs.Args()); err != nil {
		fmt.Fprintf(stderr, "afm plan: %v\n", err)
		return PlanOptions{}, errUsage
	}
	if err := planSplit(&o, approve, withSplit, withoutSplit); err != nil {
		fmt.Fprintf(stderr, "afm plan: %v\n", err)
		return PlanOptions{}, errUsage
	}
	// Only making a plan keeps how its run starts.
	if o.Mode != PlanMake {
		o.Run, o.RunGiven, o.ApproveOnly = nil, nil, false
	}
	return o, nil
}

// planRun is what afm plan is told about the run approving the plan
// starts, and which of its flags were given.
type planRun struct {
	builders  int
	weeklyCap float64
	given     map[string]bool
}

// options are the run options the plan is approved with, and the fields
// given when a kept project fills in the rest. Without one they are afm
// run's defaults with the flags given, so approving starts the run afm run
// would; the server sets the plan's own repos and their bases, tickets,
// patterns and usage limit over them.
func (p planRun) options(project string) (*RunOptions, []string) {
	var o RunOptions
	if project == "" {
		o, _, _ = runFlags("afm plan", nil, io.Discard, false)
		o.Repo = ""
	}
	o.ProjectName = project
	var given []string
	for _, f := range []struct {
		flag, field string
		set         func()
	}{
		{"builders", "Builders", func() { o.Builders = p.builders }},
		{"weekly-cap", "WeeklyCap", func() { o.WeeklyCap = p.weeklyCap }},
	} {
		if p.given[f.flag] {
			f.set()
			given = append(given, f.field)
		}
	}
	if project == "" {
		given = nil
	}
	return &o, given
}

// planRepoFlags sets the plan's repos from its --repo and --with-repo
// values. A plain --repo folder is the run's own clone. An owner/name=dir
// --repo is one of the run's repos: the one --github-repo names is the
// run's own, and with no --github-repo and no kept project the first is;
// the rest join --with-repo's. With no folder for the run's own repo it is
// . (a kept project's, with --use). A repo named twice is refused.
func planRepoFlags(o *PlanOptions, repos, with []string) error {
	var plain []string
	var specs []api.RepoOptions
	for _, v := range repos {
		if !strings.Contains(v, "=") {
			plain = append(plain, v)
			continue
		}
		r, err := api.ParseRepoFlag("--repo", v)
		if err != nil {
			return err //nolint:wrapcheck // the error names the flag and value
		}
		specs = append(specs, r)
	}
	if len(plain) > 1 {
		return fmt.Errorf("--repo %q and %q: give one folder, or owner/name=dir for each repo", plain[0], plain[1])
	}
	own := slices.IndexFunc(specs, func(r api.RepoOptions) bool {
		return o.GitHubRepo != "" && strings.EqualFold(r.GitHubRepo, o.GitHubRepo)
	})
	if own < 0 && o.GitHubRepo == "" && o.ProjectName == "" && len(specs) > 0 {
		own = 0
	}
	switch {
	case own >= 0 && len(plain) > 0:
		return fmt.Errorf("--repo %q and --repo %s=%s both give the run's own folder", plain[0], specs[own].GitHubRepo, specs[own].Repo)
	case own >= 0:
		o.GitHubRepo, o.Repo = specs[own].GitHubRepo, specs[own].Repo
		specs = slices.Delete(specs, own, own+1)
	case len(plain) > 0:
		o.Repo = plain[0]
	case o.ProjectName == "":
		o.Repo = "."
	}
	others, err := otherRepos(with, o.GitHubRepo)
	if err != nil {
		return err
	}
	return addRepos(o, others, specs)
}

// addRepos sets o's other repos to others then specs, their folders made
// absolute, refusing one named twice, the run's own included.
func addRepos(o *PlanOptions, others, specs []api.RepoOptions) error {
	seen := map[string]bool{strings.ToLower(o.GitHubRepo): o.GitHubRepo != ""}
	for _, r := range others {
		seen[strings.ToLower(r.GitHubRepo)] = true
	}
	for _, r := range specs {
		if seen[strings.ToLower(r.GitHubRepo)] {
			return fmt.Errorf("--repo %s=%s: repo %s is named twice", r.GitHubRepo, r.Repo, r.GitHubRepo)
		}
		seen[strings.ToLower(r.GitHubRepo)] = true
		var err error
		if r.Repo, err = absolute(r.Repo); err != nil {
			return err
		}
		if r.Worktrees, err = absolute(r.Worktrees); err != nil {
			return err
		}
		others = append(others, r)
	}
	o.OtherRepos = others
	return nil
}

// planSplit sets how o approves a plan proposing a foundation:
// --with-split or --without-split, only with --approve, not both.
func planSplit(o *PlanOptions, approve, with, without bool) error {
	switch {
	case with && without:
		return errors.New("give --with-split or --without-split, not both")
	case (with || without) && !approve:
		return errors.New("--with-split and --without-split only go with --approve")
	case with:
		o.Split = api.SplitWith
	case without:
		o.Split = api.SplitWithout
	}
	return nil
}

// checkPlan refuses a plan command line that cannot work. With a kept
// project, the server fills in and checks what it leaves out.
func checkPlan(o *PlanOptions, show, approve bool, rest []string) error {
	kept := o.ProjectName != ""
	switch {
	case len(rest) > 0:
		return fmt.Errorf("unexpected argument %q", rest[0])
	case show && approve:
		return errors.New("give --show or --approve, not both")
	case (show || approve) && len(o.Tickets) > 0:
		return errors.New("--ticket only makes a plan; give it without --show or --approve")
	case kept:
		o.Mode = PlanMake
		if show {
			o.Mode = PlanShow
		} else if approve {
			o.Mode = PlanApprove
		}
		return nil
	// A plan of named tickets takes its project from them on the server.
	case o.Project == "" && (show || approve || len(o.Tickets) == 0):
		return errors.New("--project is required")
	case (show || approve) && o.GitHubRepo == "":
		return errors.New("--github-repo is required")
	case show:
		o.Mode = PlanShow
		return nil
	case approve:
		o.Mode = PlanApprove
		return nil
	}
	o.Mode = PlanMake
	switch {
	case o.Team == "":
		return errors.New("--team is required")
	case o.GitHubRepo == "":
		return errors.New("--github-repo is required")
	}
	return nil
}
