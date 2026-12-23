package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/checkproc"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/commitcheck"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/golist"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/pushcheck"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/toolallow"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// repoParts are one repo's pieces in a run: its sandboxes, review gate,
// GitHub client, push and commit checks and publisher.
type repoParts struct {
	sbx     *sandbox.Manager
	gate    *review.Gate
	gh      *github.Client
	pc      *pushcheck.Checker
	commits *commitcheck.Checker
	pub     *ship.Publisher
}

// buildRepo makes the pieces of the repo o names, its sandboxes running
// stacks as Compose projects under run, its gate's agents on agents, its
// GitHub client gh's shared one for the repo.
func buildRepo(o cli.RunOptions, run string, agents *runtime.Driver, shapes naming.Shapes, tr tracker.Tracker, st *store.Store,
	runID int64, pool *github.Pool, images imageGuards, log *slog.Logger) (repoParts, error) {
	record := recordStack(st, runID, log)
	sbx, err := sandbox.New(sandbox.Config{
		Repo: o.Repo, Root: o.Worktrees, Base: o.Base, Remote: o.Remote,
		Run: run, Stack: stackFrom(o), Log: log, Branch: shapes.BranchName,
		Record: record, Prepare: o.Prepare,
		// A stale check-runner image is looked at, and rebuilt where the
		// pack allows, before each stack takes it.
		BeforeStack: beforeStack(images.of(o), record, log),
	})
	if err != nil {
		return repoParts{}, err //nolint:wrapcheck // sandbox errors name what is wrong
	}
	gate, err := review.New(agents, gateConfig(o, sbx, st, runID, log))
	if err != nil {
		return repoParts{}, err //nolint:wrapcheck // as above
	}
	gh, err := pool.Client(o.GitHubRepo)
	if err != nil {
		return repoParts{}, err //nolint:wrapcheck // as above
	}
	// Every push first passes the surface push check, which sees files a
	// shell command wrote as well as the agent's edits.
	pc, err := pushcheck.New(st, runID, o.Remote+"/"+o.Base, o.Remote)
	if err != nil {
		return repoParts{}, err //nolint:wrapcheck // as above
	}
	// Then each new commit subject is held to the commit template.
	commits := commitcheck.New(o.Remote+"/"+o.Base, o.Remote, shapes)
	// Before both, afm commits any output of its own checks the branch
	// carries back to the base, so the pull request never holds it.
	drop := checkoutput.NewDropper(st, runID, o.Remote+"/"+o.Base, shapes)
	pub, err := ship.New(tr, gh, github.Push, ship.Config{
		Base: o.Base, Remote: o.Remote, GitHubRepo: o.GitHubRepo, ReviewState: o.ReviewState, DoneState: o.DoneState,
		Check: pushChecks(drop.Drop, pc.Check, commits.Check),
		// A title takes its type and scope from what the branch changed.
		Title:  shapes.PRTitleFor,
		Change: ship.GitChange(o.Remote + "/" + o.Base),
		// A branch with no file changed gets no pull request.
		Unchanged: ship.GitUnchanged(o.Remote + "/" + o.Base),
		Warn:      warnOperator(st, runID, o.GitHubRepo, log),
	})
	if err != nil {
		return repoParts{}, err //nolint:wrapcheck // as above
	}
	return repoParts{sbx: sbx, gate: gate, gh: gh, pc: pc, commits: commits, pub: pub}, nil
}

// warnOperator puts what shipping warns of in the operator's inbox, naming
// repo and the ticket. A message that cannot be stored is logged instead.
func warnOperator(st *store.Store, runID int64, repo string, log *slog.Logger) func(ctx context.Context, key, text string) {
	return func(ctx context.Context, key, text string) {
		body := fmt.Sprintf("%s (%s): %s", repo, key, text)
		if _, err := st.SendMessage(ctx, store.Message{RunID: runID, From: "afm", To: operator, Kind: store.KindInfo, Body: body}); err != nil {
			log.Warn("tell the operator", "run", runID, "ticket", key, "warning", body, "err", err)
		}
	}
}

// gateConfig is the review gate of the repo o names: its checks, in-stack
// checks and one-test command.
func gateConfig(o cli.RunOptions, sbx *sandbox.Manager, st *store.Store, runID int64, log *slog.Logger) review.Config {
	checks := make([]review.Check, len(o.Checks))
	for i, c := range o.Checks {
		checks[i] = review.Check{Name: c, Command: c}
	}
	stackChecks := make([]review.Check, len(o.StackChecks))
	for i, c := range o.StackChecks {
		stackChecks[i] = review.Check{Name: "in-stack: " + c, Command: c, PreparesStack: slices.Contains(o.StackSetupChecks, c)}
	}
	var local []review.Check
	for _, c := range o.CILocalOnly {
		local = append(local, review.Check{Name: c, Command: c})
	}
	return review.Config{
		LocalChecks: local,
		Checks:      checks, MaxRounds: o.ReviewRounds, CheckTimeout: o.CheckTimeout,
		QAArgs:       toolallow.WithDenied(qaArgs(o.Checks, o.TestCommand, o.StackTestCommand != ""), o.BuilderDeny),
		ReviewerArgs: reviewerArgs(o.GateSkill, o.GateTools, o.StackTestCommand != ""), BuilderArgs: builderArgs(o.BuilderAllow, o.BuilderTools, o.BuilderDeny),
		TestCommand: o.TestCommand, StackChecks: stackChecks, InStack: inStack{sbx},
		GateSkill: o.GateSkill, GateBase: o.Base, GateMaySkip: o.GateMaySkip, GateMustRun: o.GateMustRun, StackTest: o.StackTestCommand != "",
		GateRanArg: o.GateRanArg, GateNotesArg: o.GateNotesArg, GateWithQA: o.GateWithQA, GateTimeCap: o.GateTimeCap, GateSkipsQA: o.GateSkipsQA,
		Record: recordStack(st, runID, log), LastResult: lastResult(st, runID, log), Stack: stackName(st, runID, log),
		Groups: &checkproc.Recorder{Groups: st, RunID: runID, Log: log},
	}
}

// lastResult gives the gate the newest result of a ticket's check in the
// run. One that cannot be read is logged and treated as none, so the check
// runs.
func lastResult(st *store.Store, runID int64, log *slog.Logger) func(ctx context.Context, key, name string) (checkrun.Result, bool) {
	return func(ctx context.Context, key, name string) (checkrun.Result, bool) {
		res, ok, err := checkrun.Last(ctx, st, runID, key, name)
		if err != nil {
			if log != nil {
				log.Warn("read a check's last result", "ticket", key, "check", name, "err", err)
			}
			return checkrun.Result{}, false
		}
		return res, ok
	}
}

// buildLanes makes a lane for each of the run's other repos. Each gate's
// agents run on a driver of its own, whose hooks hold QA to that repo's
// one-test command. Each lane names branches, titles and commits by
// named's shapes for its repo, as that repo's CLAUDE.md states them.
func buildLanes(runner *claudecli.Runner, o cli.RunOptions, lanes []cli.RunOptions, named func(string) naming.Shapes, tr tracker.Tracker,
	st *store.Store, runID int64, afm string, gh *github.Pool, images imageGuards, log *slog.Logger) (map[string]scheduler.Lane, error) {
	if err := checkWorktreeRoots(o, lanes); err != nil {
		return nil, err
	}
	out := map[string]scheduler.Lane{}
	for _, lo := range lanes {
		lo = withRunSettings(o, lo)
		shapes := named(lo.GitHubRepo)
		agents, err := agentDriver(runner, lo, st, runID, afm, log)
		if err != nil {
			return nil, err
		}
		parts, err := buildRepo(lo, laneRunName(runID, o.GitHubRepo, lo.GitHubRepo), agents, shapes, tr, st, runID, gh, images, log.With("repo", lo.GitHubRepo))
		if err != nil {
			return nil, fmt.Errorf("repo %s: %w", lo.GitHubRepo, err)
		}
		out[strings.ToLower(lo.GitHubRepo)] = scheduler.Lane{
			Sandboxes: parts.sbx, Gate: parts.gate, Bases: parts.sbx, Shipper: parts.pub, CI: parts.gh, Reviews: parts.gh, PRFiles: parts.gh,
			Commits: parts.commits, Schema: parts.pc, Pushes: parts.pc, Base: lo.Remote + "/" + lo.Base, CommitShape: shapes.CommitShape(),
			Packages: golist.Repo{Dir: lo.Repo},
			// Every builder turn of its tickets, not only the gate's fix
			// rounds, refuses its own recipe's builder_deny.
			BuilderArgs: builderArgs(lo.BuilderAllow, lo.BuilderTools, lo.BuilderDeny),
		}
	}
	return out, nil
}

// laneDirs are the clones of a run's repos by owner/name, made absolute:
// its own repo's, dir, and each lane's.
func laneDirs(own, dir string, lanes []cli.RunOptions) (map[string]string, error) {
	out := map[string]string{}
	if own != "" {
		out[own] = dir
	}
	for _, l := range lanes {
		d, err := filepath.Abs(l.Repo)
		if err != nil {
			return nil, fmt.Errorf("find the repo of %s: %w", l.GitHubRepo, err)
		}
		out[l.GitHubRepo] = d
	}
	return out, nil
}

// checkWorktreeRoots refuses two of a run's repos whose worktrees would go
// under one root: a ticket key in both would share a folder.
func checkWorktreeRoots(o cli.RunOptions, lanes []cli.RunOptions) error {
	seen := map[string]string{}
	for _, r := range append([]cli.RunOptions{o}, lanes...) {
		root, err := filepath.Abs(r.Worktrees)
		if err != nil {
			return fmt.Errorf("find the worktree root of %s: %w", r.GitHubRepo, err)
		}
		if other, ok := seen[root]; ok {
			return fmt.Errorf("%s and %s would keep their worktrees under one root, %s; give each repo its own", other, r.GitHubRepo, root)
		}
		seen[root] = r.GitHubRepo
	}
	return nil
}

// laneRunName names the sandboxes of a run's repo, and so its tickets'
// Compose projects: the run's own repo keeps runName, another adds its
// owner/name, so no two repos' stacks share a project.
func laneRunName(runID int64, runRepo, repo string) string {
	if r := strings.ToLower(strings.TrimSpace(repo)); r != "" && r != strings.ToLower(strings.TrimSpace(runRepo)) {
		return runName(runID) + "-" + r
	}
	return runName(runID)
}

// laneOptions are the options of each repo the approved plan puts tickets
// in other than the run's own: those of the kept project of that repo, or
// of the run's other repo of that name, with the pack's recipe filling its
// stack. A repo neither gives a folder for is refused, naming its tickets,
// rather than built in the run's repo.
// Worktrees not given go beside the run's own, under the repo's folder.
func laneOptions(ctx context.Context, st *store.Store, o cli.RunOptions, p pack.Pack, approved plan.Plan) ([]cli.RunOptions, error) {
	byRepo := map[string][]string{}
	for _, t := range approved.Tickets {
		if r := strings.ToLower(strings.TrimSpace(t.Repo)); r != "" && r != strings.ToLower(o.GitHubRepo) {
			byRepo[r] = append(byRepo[r], t.Key)
		}
	}
	if len(byRepo) == 0 {
		return nil, nil
	}
	projects, err := readProjects(ctx, st)
	if err != nil {
		return nil, err
	}
	own := map[string]api.RepoOptions{}
	for _, r := range o.OtherRepos {
		own[strings.ToLower(strings.TrimSpace(r.GitHubRepo))] = r
	}
	var out []cli.RunOptions
	for _, repo := range slices.Sorted(maps.Keys(byRepo)) {
		lo, err := laneBase(o, repo, byRepo[repo], projects, own)
		if err != nil {
			return nil, err
		}
		lo = laneFrom(o, repo, lo, p)
		if len(lo.Checks)+len(lo.StackChecks) == 0 {
			return nil, noLaneChecks(repo, byRepo[repo])
		}
		if lo.Base, err = runBase(ctx, repo, lo.Repo, lo.Remote, lo.Base, plannedBase(approved, repo)); err != nil {
			return nil, err
		}
		out = append(out, lo)
	}
	return out, nil
}

// noLaneChecks refuses a repo the plan builds keys in that has no checks,
// as when the run's own are only in-stack ones of its own repo, naming
// every way to give it some, rather than starting a run whose review gate
// cannot pass them.
func noLaneChecks(repo string, keys []string) error {
	return fmt.Errorf("the plan builds %s in %s, which has no checks: give them with --with-repo %s=<dir>,check=<command> "+
		"(repeat check= for more), keep them on its project with afm project set <name> check=<command> "+
		"or afm project add <name> --github-repo %s --check <command>, or add a [stacks.<name>] recipe with checks for it to the pack: %w",
		strings.Join(keys, ", "), repo, repo, repo, ErrRefused)
}

// plannedBase is the base the approved plan recorded for repo, its own
// case aside; empty when it recorded none.
func plannedBase(approved plan.Plan, repo string) string {
	for r, base := range approved.RepoBases {
		if strings.EqualFold(r, repo) {
			return base
		}
	}
	return ""
}

// laneBase is a lane's options before the run's settings and the pack's
// recipe: those of the kept project the run's other repo of that name
// names (the run's own when it names the run's project), else its kept
// project's, else the run's own, with the run's other repo setting its
// folder. One neither gives a folder for is refused, naming its tickets.
func laneBase(o cli.RunOptions, repo string, keys []string, projects keptProjects,
	own map[string]api.RepoOptions) (cli.RunOptions, error) {
	other, named := own[repo]
	switch {
	case named && other.Project != "" && other.Project == o.ProjectName:
		return withRepo(runAsLane(o), other), nil
	case named && other.Project != "":
		lo, kept := projects.byName[other.Project]
		if !kept {
			return cli.RunOptions{}, fmt.Errorf("%s takes its options from project %s, which is no longer kept: %w", repo, other.Project, ErrRefused)
		}
		return withRepo(lo, other), nil
	}
	lo, kept := projects.byRepo[repo]
	if !named && (!kept || lo.Repo == "") {
		return cli.RunOptions{}, fmt.Errorf("the plan builds %s in %s, which neither the run's repos nor a kept project builds from a folder here; "+
			"give it with --with-repo %s=<dir>, or add a project with afm project add --github-repo %s: %w",
			strings.Join(keys, ", "), repo, repo, repo, ErrRefused)
	}
	if !kept {
		lo = runAsLane(o)
	}
	if named {
		lo = withRepo(lo, other)
	}
	return lo, nil
}

// runAsLane is the run's own options as those of another repo no kept
// project builds: its checks and one-test command, but not its folder,
// base, remote, worktrees or stack, which are its own repo's.
func runAsLane(o cli.RunOptions) cli.RunOptions {
	lo := o
	lo.Repo, lo.Base, lo.Remote, lo.Worktrees, lo.OtherRepos = "", "", "", "", nil
	lo.Compose, lo.SetupService, lo.Setup, lo.StackImage, lo.StackChecks, lo.StackTestCommand, lo.StackEgress = nil, "", "", "", nil, "", false
	lo.Prepare, lo.StackSetupChecks = nil, nil
	return lo
}

// withRepo sets a lane's folder from the run's other repo r, and its base,
// remote, worktrees and checks when r gives them.
func withRepo(lo cli.RunOptions, r api.RepoOptions) cli.RunOptions {
	lo.Repo = r.Repo
	lo.Base, lo.Remote, lo.Worktrees = cmp.Or(r.Base, lo.Base), cmp.Or(r.Remote, lo.Remote), cmp.Or(r.Worktrees, lo.Worktrees)
	if len(r.Checks) > 0 {
		lo.Checks = r.Checks
	}
	return lo
}

// laneFrom is a lane's options: its project's repo options, with the run's
// own settings, and the pack's recipe for the repo filling its stack.
func laneFrom(o cli.RunOptions, repo string, lo cli.RunOptions, p pack.Pack) cli.RunOptions {
	lo.GitHubRepo = repo
	lo.Remote = cmp.Or(lo.Remote, "origin")
	if lo.Worktrees == "" {
		lo.Worktrees = filepath.Join(filepath.Dir(o.Worktrees), filepath.Base(lo.Repo))
	}
	lo = withRunSettings(o, lo)
	// The run's own repo's deny is its own; this repo has its recipe's.
	lo.BuilderDeny = nil
	lo.CILocalOnly = ciLocalOnly(lo, p)
	if r, ok := p.Recipe(repo); ok {
		lo = fillRecipe(lo, r)
	}
	return lo
}

// withRunSettings gives a lane the run's own store, review rounds, check
// timeout, approved builder tools and tracker states: those are the run's,
// whichever repo a ticket is in.
func withRunSettings(o, lo cli.RunOptions) cli.RunOptions {
	lo.Store, lo.ReviewRounds, lo.CheckTimeout, lo.BuilderAllow = o.Store, o.ReviewRounds, o.CheckTimeout, o.BuilderAllow
	lo.ReviewState, lo.DoneState = o.ReviewState, o.DoneState
	lo.GateSkill, lo.GateTools = o.GateSkill, o.GateTools
	lo.GateMaySkip, lo.GateMustRun = o.GateMaySkip, o.GateMustRun
	lo.GateRanArg, lo.GateNotesArg, lo.GateWithQA, lo.GateTimeCap, lo.GateSkipsQA = o.GateRanArg, o.GateNotesArg, o.GateWithQA, o.GateTimeCap, o.GateSkipsQA
	lo.BuilderTools = o.BuilderTools
	return lo
}

// withPackGate gives a run the pack's review gate: its skill, the tools the
// reviewer may use for it, and what it may skip and must run; and the
// extra tools the pack gives builders.
func withPackGate(o cli.RunOptions, p pack.Pack) cli.RunOptions {
	o.GateSkill, o.GateTools = p.Review.GateSkill, p.Review.GateTools
	o.GateMaySkip, o.GateMustRun = p.Review.GateMaySkip, p.Review.GateMustRun
	r := p.Review
	o.GateRanArg, o.GateNotesArg, o.GateWithQA, o.GateTimeCap, o.GateSkipsQA = r.GateRanArg, r.GateNotesArg, r.GateWithQA, r.GateTimeCap, r.GateSkipsQA
	o.BuilderTools = p.Build.BuilderTools
	o.CILocalOnly = ciLocalOnly(o, p)
	return o
}

// keptProjects are the kept projects' options: by GitHub repo in lower
// case, the first by name for a repo kept twice, and by name.
type keptProjects struct {
	byRepo, byName map[string]cli.RunOptions
}

// repoProjects are the kept projects' options by GitHub repo, as
// keptProjects keeps them.
func repoProjects(ctx context.Context, st *store.Store) (map[string]cli.RunOptions, error) {
	k, err := readProjects(ctx, st)
	return k.byRepo, err
}

func readProjects(ctx context.Context, st *store.Store) (keptProjects, error) {
	ps, err := st.ListProjects(ctx)
	if err != nil {
		return keptProjects{}, err //nolint:wrapcheck // store errors say what failed
	}
	out := keptProjects{byRepo: map[string]cli.RunOptions{}, byName: map[string]cli.RunOptions{}}
	for _, p := range ps {
		var o cli.RunOptions
		if err := json.Unmarshal([]byte(p.Options), &o); err != nil {
			return keptProjects{}, fmt.Errorf("read project %s: %w", p.Name, err)
		}
		out.byName[p.Name] = o
		if r := strings.ToLower(o.GitHubRepo); r != "" && out.byRepo[r].Repo == "" {
			out.byRepo[r] = o
		}
	}
	return out, nil
}
