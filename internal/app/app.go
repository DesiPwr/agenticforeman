// Package app wires afm's real pieces together for the command line: the
// store, the pack's tracker, worktrees, the Claude CLI runner, the review gate and GitHub.
package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/golist"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/linear"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/release"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/testcmd"
	"github.com/DesiPwr/agenticforeman/internal/toolallow"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// builderArgs let a builder edit files and run the commands building needs,
// with the patterns the run's plan was approved with and the tools the
// pack's builder_tools add, and refuse the ones afm keeps for itself and
// the repo's recipe denies. QA and the reviewer never get the added ones.
func builderArgs(extra, packTools, deny []string) []string {
	return toolallow.BuilderArgsDenying(slices.Concat(extra, packTools), deny)
}

// grantedTools are the tools of want that args' --allowedTools name, in
// want's order: what an agent given args may call of them.
func grantedTools(args, want []string) []string {
	var allowed []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--allowedTools" {
			allowed = append(allowed, strings.Split(args[i+1], ",")...)
		}
	}
	var out []string
	for _, w := range want {
		if slices.Contains(allowed, w) && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// logAgentTools says, as a run starts or continues, which of the pack's
// tools its builders and gate reviewers may call, read from the flags each
// is given rather than from the pack, so a tool the pack names that an
// agent is not given shows as missing here.
func logAgentTools(log *slog.Logger, continued bool, p pack.Pack, o cli.RunOptions, builder []string) {
	msg := "the run starts: its agents may call these tools beyond afm's own"
	if continued {
		msg = "the run continues: its agents may call these tools beyond afm's own"
	}
	gate := reviewerArgs(o.GateSkill, o.GateTools, o.StackTestCommand != "")
	b, g := grantedTools(builder, p.Build.BuilderTools), grantedTools(gate, p.Review.GateTools)
	log.Info(msg, "builder_tools", strings.Join(b, ","), "gate_tools", strings.Join(g, ","))
	if len(b) < len(p.Build.BuilderTools) || len(g) < len(p.Review.GateTools) {
		log.Warn("the run's agents are not given every tool the pack names", "pack_builder_tools", strings.Join(p.Build.BuilderTools, ","),
			"pack_gate_tools", strings.Join(p.Review.GateTools, ","))
	}
}

// builderRisks are why each risky pattern of a run's is risky, or nil when
// none is.
func builderRisks(patterns []string) map[string]string {
	var out map[string]string
	for _, p := range patterns {
		if why := toolallow.Risk(p); why != "" {
			if out == nil {
				out = map[string]string{}
			}
			out[p] = why
		}
	}
	return out
}

// warnRiskyBuilderPatterns says, as a run starts, which of its builder
// patterns are risky. A run only gets them by repeating its plan's
// patterns, so the line says both were given.
func warnRiskyBuilderPatterns(log *slog.Logger, patterns []string) {
	for _, p := range patterns {
		if why := toolallow.Risk(p); why != "" {
			log.Warn("builders may run a risky pattern, approved with the plan and repeated on afm run", "pattern", p, "risk", why)
		}
	}
}

// contractRead is the hub's one contract tool the gate's agents get: under
// dontAsk an ungranted tool is denied, and a check against a frozen contract
// then reaches a person as not run.
const contractRead = hub.ToolPrefix + "contract_get"

// reviewerArgs give the reviewer reading tools only, the run's frozen
// contracts among them. With the pack's gate
// skill it may also invoke skills, use gateTools, which pack loading
// already held to reading tools and command patterns that do not write,
// and, when the run tests inside a ticket's stack, run one test there
// through the hub. A skill's allowed-tools may grant more, so the write
// tools are also denied, which no allow overrides, and the hub's
// pre-tool-use hook holds the reviewer's shell to its git reads and the
// gate's commands.
func reviewerArgs(gateSkill string, gateTools []string, stackTest bool) []string {
	tools := "Read,Grep,Glob,Bash(git diff *),Bash(git log *),Bash(git show *)," + contractRead
	if gateSkill == "" {
		return []string{"--permission-mode", "dontAsk", "--allowedTools", tools}
	}
	all := append([]string{tools, "Skill"}, gateTools...)
	if stackTest {
		all = append(all, hub.ToolPrefix+"stack_test")
	}
	tools = strings.Join(all, ",")
	return []string{"--permission-mode", "dontAsk", "--allowedTools", tools, "--disallowedTools", "Write,Edit,MultiEdit,NotebookEdit"}
}

// qaArgs give QA the reviewer's reading tools and the repo's own checks, with
// or without extra arguments, so it can run them and one test at a time but
// never edit. No curl: a pattern cannot stop it writing files or sending any
// readable file to any host, so QA reaches the stack through the checks.
// testCommand, when set, lets QA start the one-test command too; the
// pre-tool-use hook holds the rest of it to the template, since a pattern
// would also let through go test's flags that write files.
func qaArgs(checks []string, testCommand string, stackTest bool) []string {
	tools := []string{"Read", "Grep", "Glob", "Bash(git diff *)", "Bash(git log *)", "Bash(git show *)", contractRead}
	for _, c := range checks {
		tools = append(tools, "Bash("+c+")", "Bash("+c+" *)")
	}
	if t, err := testcmd.Parse(testCommand); err == nil {
		tools = append(tools, "Bash("+t.Prefix()+" *)")
	}
	// One test inside the stack goes through the hub, which runs docker for
	// QA; QA itself never can.
	if stackTest {
		tools = append(tools, hub.ToolPrefix+"stack_test")
	}
	return []string{"--permission-mode", "dontAsk", "--allowedTools", strings.Join(tools, ",")}
}

// buildFunc builds a prepared run until it finishes or ctx ends, then
// records how it ended and closes what prepare opened.
type buildFunc func(ctx context.Context) error

// ErrNoLinearKey is returned when afm's environment has no LINEAR_API_KEY.
// It is the server's setup that is wrong, not the call.
var ErrNoLinearKey = errors.New("LINEAR_API_KEY is not set; load it into afm's environment")

// runnerConfig is how every agent runs: with the pack's rules after its
// role brief and the pack's plugins loaded.
func runnerConfig(model string, timeCap time.Duration, usageMax float64, p pack.Pack) claudecli.Config {
	return claudecli.Config{Model: model, TimeCap: timeCap, UsageMax: usageMax, Rules: p.RuleText(), PluginDirs: p.PluginDirs}
}

// prepareLogged is prepare logging to log, with the run's ID on every line
// once the run is known, so the server keeps them as the run's log. The
// run's GitHub clients are gh's, and its Linear client waits on lim's rate
// limit, both of which a server shares across its runs. ready, when set, is
// the server's Readier for the run with that ID; workers, when set, gives
// the run the server's worker machines.
func prepareLogged(ctx context.Context, o cli.RunOptions, p pack.Pack, getenv func(string) string, home string,
	gh *github.Pool, lim *linear.Limiter, ready func(int64) scheduler.Readier, workers runWorkersHook, log *slog.Logger) (store.Run, buildFunc, error) {
	// afm never runs from a branch it may be changing: only a tagged release
	// builds tickets, unless the operator says otherwise for development.
	if !release.IsRelease(o.Version) && !o.AllowDevBuild {
		return store.Run{}, nil, fmt.Errorf("afm %s is not a tagged release; install one with afm self-update, "+
			"or pass --allow-dev-build to run this build anyway: %w", o.Version, ErrRefused)
	}
	// With no pack, the run's tickets are its own repository's issues.
	p = p.ForRepo(o.GitHubRepo, o.Team)
	tr, err := openSharedTracker(p, getenv, lim)
	if err != nil {
		return store.Run{}, nil, err
	}
	o = withDefaults(o, home)
	if err := os.MkdirAll(filepath.Dir(o.Store), 0o700); err != nil {
		return store.Run{}, nil, fmt.Errorf("create store directory: %w", err)
	}
	st, err := store.Open(ctx, o.Store)
	if err != nil {
		return store.Run{}, nil, err //nolint:wrapcheck // store errors name the file already
	}
	var closers []func()
	closeAll := func() {
		for _, c := range slices.Backward(closers) {
			c()
		}
		_ = st.Close()
	}
	pr, err := prepareIn(ctx, o, p, tr, getenv, st, &closers, gh, ready, workers, log)
	if err != nil {
		closeAll()
		return store.Run{}, nil, err
	}
	log = log.With("run", pr.run.ID)
	return pr.run, func(ctx context.Context) error {
		defer closeAll()
		// A build stopped before it began builds nothing, not even the
		// scheduler's first pass; the run is recorded stopped, as a run
		// stopped while it builds is, and whoever stopped it may say otherwise.
		if err := ctx.Err(); err != nil {
			return errors.Join(err, st.SetRunState(context.WithoutCancel(ctx), pr.run.ID, store.RunStopped))
		}
		// The scheduler's errors already say what stopped the run. Zero is
		// a caller that did not say, not "reclaim every stalled ticket now".
		return runToEnd(ctx, st, pr.run.ID, func(ctx context.Context) error {
			return whileSampling(ctx, pr.sampler, func(ctx context.Context) error {
				return withChecks(ctx, st, pr.run.ID, runChecks{disk: pr.disk, timeout: pr.checkTimeout, admit: pr.admit, docker: pr.docker}, log, pr.sched.Run)
			})
		}, pr.sbx, cmp.Or(o.StalledKeep, defaultStalledKeep), log)
	}, nil
}

// readierOf is ready's Readier for run runID; none without ready, as for a
// run started outside a server, whose drafts the next server's sweep marks.
func readierOf(ready func(int64) scheduler.Readier, runID int64) scheduler.Readier {
	if ready == nil {
		return nil
	}
	return ready(runID)
}

// rerouterOf is the server's rerouter for run runID, which its readier
// also is: it plans a ticket the run finds belongs in another repo on
// that repo. None without a server.
func rerouterOf(ready func(int64) scheduler.Readier, runID int64) scheduler.Rerouter {
	rr, _ := readierOf(ready, runID).(scheduler.Rerouter)
	return rr
}

// prepared is a run ready to build: its scheduler, its sandboxes for
// reclaiming stalled ones once it ends, and its resource sampler.
type prepared struct {
	run     store.Run
	sched   *scheduler.Scheduler
	sbx     reclaimer
	sampler *resources.Sampler
	disk    *disk.Guard // holds the run's checks while a disk is low
	// admit holds each in-stack check until this machine has room.
	admit sandbox.Admitter
	// docker is the Docker the run's stacks run on, nil with no stack; the
	// run removes check containers an ended afm left there.
	docker sandbox.Docker
	// checkTimeout is the run's check timeout as its settings last set it,
	// which the checks builders ask for take.
	checkTimeout func() time.Duration
}

// runBasics is o held to the server's plan usage limit, its one setting,
// rather than the run's own, so the run's runner, capacity checks
// and record all start from it; and afm's own path, for the hub and hooks.
func runBasics(ctx context.Context, st *store.Store, o cli.RunOptions) (cli.RunOptions, string, error) {
	limit, err := st.UsageLimit(ctx)
	if err != nil {
		return o, "", err //nolint:wrapcheck // store errors say what failed
	}
	o.UsageMax = limit
	afm, err := os.Executable()
	if err != nil {
		return o, "", fmt.Errorf("find afm's own path for the hub and hooks: %w", err)
	}
	return o, afm, nil
}

// prepareIn finds the run's approved plan and builds its scheduler on st,
// adding to closers what must be closed once the run ends.
func prepareIn(ctx context.Context, o cli.RunOptions, p pack.Pack, tr tracker.Tracker, getenv func(string) string, st *store.Store,
	closers *[]func(), gh *github.Pool, ready func(int64) scheduler.Readier, workers runWorkersHook, log *slog.Logger) (prepared, error) {
	// Read from the pack here, however the run's options reached it, as a
	// continue's are read back from the store. The pack's builder and gate
	// tools are taken here too, not only for the gate and agent driver:
	// the scheduler's builder flags, worker hooks and missing servers are
	// made from these options, and without them every builder turn of the
	// run's own repo was refused the pack's builder_tools.
	o = withPackGate(withDeny(o, p), p)
	o, afm, err := runBasics(ctx, st, o)
	if err != nil {
		return prepared{}, err
	}
	// The run is the approved plan's, found first, because each agent's hub
	// token names it and the plan's surfaces and edges are recorded under it.
	by := getenv("USER")
	r, approved, err := runToBuild(ctx, st, o, by, func(ctx context.Context) (store.Run, error) {
		runner, err := claudecli.New(runnerConfig(o.Model, o.TimeCap, o.UsageMax, p))
		if err != nil {
			return store.Run{}, err //nolint:wrapcheck // configuration errors read on their own
		}
		po := runPlanOptions(o, by)
		// A ticket QA failed since its last merge is a QA rework.
		po.QAFailedState, po.DoneState = p.Statuses.QAFailed, p.Statuses.Done
		// The run's tools already hold the recipe's, so this only says which applies.
		if po, err = planRecipe(po, p, os.Stderr); err != nil {
			return store.Run{}, err
		}
		r, _, err := makePlan(ctx, st, po, namesFrom(p, getenv, o.Store), tr, runner, os.Stderr)
		return r, err
	})
	if err != nil {
		return prepared{}, err
	}
	warnRiskyBuilderPatterns(log.With("run", r.ID), o.BuilderAllow)
	// Branches, titles and commits follow the shapes approved with the plan;
	// no agent chooses them. Each repo's lane takes its own repo's.
	named := laneShapes(approved, p.Git)
	p.Git = runShapes(approved, p.Git)
	stopped := func(err error) (prepared, error) {
		return prepared{}, errors.Join(err, st.SetRunState(context.WithoutCancel(ctx), r.ID, store.RunStopped))
	}
	if o, err = takenOnPlanBase(ctx, st, r.ID, o, approved, log); err != nil {
		return stopped(err)
	}
	// The plan's tickets in other repos are built in a lane of their own.
	lanes, err := laneOptions(ctx, st, o, p, approved)
	if err != nil {
		return stopped(err)
	}
	// Every repo is kept as GitHub spells it before the run's are recorded.
	o, lanes = spellRepos(ctx, st, gh, o, lanes, log)
	if err := recordRunRepos(ctx, st, r.ID, o, lanes); err != nil {
		return stopped(err)
	}
	// The resources page shows the plan usage limits the gate enforces, so
	// those left out are recorded as their defaults.
	lim := capacity.Limits{UsageMax: o.UsageMax, WeeklyCap: o.WeeklyCap}.WithDefaults(1)
	if err := st.SetRunLimits(ctx, r.ID, lim.UsageMax, lim.WeeklyCap); err != nil {
		return stopped(err)
	}
	r.Base = o.Base
	deps, runner, err := buildLogged(o, p, tr, st, r.ID, afm, lanes, named, gh, log.With("run", r.ID))
	if err != nil {
		return stopped(err)
	}
	guard := runDisk(o, p, st, r.ID, lanes, deps.Log)
	useDisk(deps, guard)
	// Every in-stack check waits for room on this machine.
	admit := runCheckQueue(st, r, o.Store, stackDocker(o, lanes), deps.Log)
	useCheckQueue(deps, admit)
	tune, err := runTuner(ctx, st, r.ID, o, p, runner, deps)
	if err != nil {
		return stopped(err)
	}
	approved = askOnContinue(ctx, st, r.ID, o.Continue != 0, approved, deps.Architect, deps.Log)
	approved = linkOrder(ctx, st, r.ID, approved, tr, deps.Log)
	approved = withEarlierContractLinks(ctx, st, r, approved, deps.Log)
	deps.Plan, deps.Joiner = approved, joinerOf(deps, st, r, o, namesFrom(p, getenv, o.Store), approved)
	deps.Readier, deps.Rerouter = readierOf(ready, r.ID), rerouterOf(ready, r.ID)
	deps.MCPProbe = mcpProbe{runner: runner, dir: o.Repo}
	// Each ticket's machine is scored, and the reason kept on the ticket
	//. Every machine in this server's store joined this server.
	deps.Placement = runPlacement(st, o, p, deps)
	// A ticket a person pinned builds on that machine alone.
	deps.Pins = st
	// The server's worker machines build the tickets placed on them, each
	// adding its approved slots to how many build at once.
	deps.Workers = runWorkersOf(ctx, workers, o, lanes, p, named, r.ID, deps.Log)
	// Under serve with worker machines, a ticket placed on a worker builds
	// there; the scheduler hands it through Remote only when the
	// run has no Workers.
	workerSideOf(&deps, ready, r.ID, o.GitHubRepo, ticketRepos(approved), builderSpecs(o, lanes))
	sbx, err := runSandboxes(deps, closers)
	if err != nil {
		return stopped(err)
	}
	noChecksGrace, noChecksAllowed := ciNoChecks(o, p)
	runBuilderArgs := builderArgs(o.BuilderAllow, o.BuilderTools, o.BuilderDeny)
	logAgentTools(deps.Log, o.Continue != 0, p, o, runBuilderArgs)
	sched, err := scheduler.New(deps, scheduler.Config{
		RunID:              r.ID,
		Query:              runQuery(o, approved),
		Pools:              runPools(o, p),
		PollInterval:       o.Poll,
		InProgressState:    o.InProgressState,
		DoneState:          o.DoneState,
		DecisionsInTracker: p.Decisions.TrackerKinds(),
		Base:               o.Remote + "/" + o.Base,
		BuilderArgs:        runBuilderArgs,
		References:         p.References,
		ReferenceRoot:      referenceRoot(o.Store),
		Runtime:            "claude-cli",
		CommitShape:        p.Git.CommitShape(),
		LeaseIdle:          o.LeaseIdle,
		ReviewChecks:       p.CI.Reviews,
		RerunFailed:        func(ctx context.Context) bool { return switchOn(ctx, st, api.SwitchRerun) },
		CIIgnore:           ciIgnore(o, p),
		LocalChecks:        ciLocalOnly(o, p),
		TestCommands:       o.TestCommands,
		CheckRepeatMax:     o.CheckRepeatMax,
		CINoChecksGrace:    noChecksGrace,
		CINoChecksAllowed:  noChecksAllowed,
		Tune:               tune,
		TicketRepos:        ticketRepos(approved),
		Repos:              runRepoNames(o),
		GitHubLow:          func() bool { low, _ := gh.Meter().Low(); return low },
		Epic:               runEpic(r.Epic, approved),
		MissingServers:     runMissingServers(o, lanes, deps.Log),
	})
	if err != nil {
		return stopped(err)
	}
	sampler, err := runSampler(st, r.ID, samplerDeps{Live: runner.Live, Plan: runner.PlanUsage, Windows: runner.UsageWindows,
		Stack: hasStack(o, lanes), Repo: o.GitHubRepo, Log: deps.Log, Disk: guard.Space})
	if err != nil {
		return stopped(err)
	}
	return prepared{run: r, sched: sched, sbx: sbx, sampler: sampler, disk: guard, admit: admit, docker: runDocker(o, lanes),
		checkTimeout: gateCheckTimeout(deps.Gate)}, nil
}

// runDocker is the Docker the run's stacks run on, nil when it has none.
func runDocker(o cli.RunOptions, lanes []cli.RunOptions) sandbox.Docker {
	if !hasStack(o, lanes) {
		return nil
	}
	return sandbox.CLI()
}

// onPlanBase is o building on the base approved with its plan, recorded on
// the run: the board shows the branch a run builds on, known only once it
// starts.
func onPlanBase(ctx context.Context, st *store.Store, runID int64, o cli.RunOptions, approved plan.Plan) (cli.RunOptions, error) {
	o, err := withPlanBase(ctx, o, approved)
	if err != nil {
		return cli.RunOptions{}, err
	}
	return o, st.SetRunBase(ctx, runID, o.Base) //nolint:wrapcheck // store errors say what failed
}

// runPlanOptions are the options of the plan a run makes when it has none
// approved: the run's tracker query and every repo it holds.
func runPlanOptions(o cli.RunOptions, by string) cli.PlanOptions {
	return cli.PlanOptions{Mode: cli.PlanMake, Project: o.Project, Team: o.Team, GitHubRepo: o.GitHubRepo,
		ReadyState: o.ReadyState, Repo: o.Repo, RepoName: o.RepoName, RepoDescription: o.RepoDescription, RepoStack: o.RepoStack, By: by, Version: o.Version, BuilderAllow: o.BuilderAllow, Tickets: o.Tickets,
		OtherRepos: o.OtherRepos, Base: o.Base, Remote: o.Remote}
}

// recordRunRepos records the repos a run builds in, each with its clone,
// remote, base and worktree root: the run's GitHub repo first, then its
// lanes'. A run with no GitHub repo records none and reads back as before.
func recordRunRepos(ctx context.Context, st *store.Store, runID int64, o cli.RunOptions, lanes []cli.RunOptions) error {
	if o.GitHubRepo == "" {
		return nil
	}
	list := make([]store.RunRepo, 0, len(lanes)+1)
	for _, r := range append([]cli.RunOptions{o}, lanes...) {
		dir, err := filepath.Abs(r.Repo)
		if err != nil {
			return fmt.Errorf("find the repo of %s: %w", r.GitHubRepo, err)
		}
		list = append(list, store.RunRepo{Repo: r.GitHubRepo, Dir: dir, Remote: r.Remote, Base: r.Base, Worktrees: r.Worktrees})
	}
	return st.SetRunRepos(ctx, runID, list) //nolint:wrapcheck // store errors say what failed
}

// runSandboxes are what reclaims the run's stalled sandboxes in every one
// of its repos once it ends, each repo's closed with the run: their IPv6
// forwarders live in this process, while stacks outlive it.
func runSandboxes(deps scheduler.Deps, closers *[]func()) (reclaimer, error) {
	all := []scheduler.Sandboxes{deps.Sandboxes}
	for _, name := range slices.Sorted(maps.Keys(deps.Lanes)) {
		all = append(all, deps.Lanes[name].Sandboxes)
	}
	var rs reclaimers
	for _, s := range all {
		if c, ok := s.(interface{ Close() }); ok {
			*closers = append(*closers, c.Close)
		}
		r, ok := s.(reclaimer)
		if !ok {
			return nil, errors.New("the run's sandboxes cannot reclaim stalled ones")
		}
		rs = append(rs, r)
	}
	if len(rs) == 1 {
		return rs[0], nil
	}
	return rs, nil
}

// reclaimers reclaims in each of several repos' sandboxes.
type reclaimers []reclaimer

func (rs reclaimers) Reclaim(ctx context.Context, keep time.Duration, building map[string]bool) ([]string, error) {
	return rs.each(func(r reclaimer) ([]string, error) { return r.Reclaim(ctx, keep, building) })
}

func (rs reclaimers) Reclaimable(ctx context.Context, keep time.Duration, building map[string]bool) ([]string, error) {
	return rs.each(func(r reclaimer) ([]string, error) { return r.Reclaimable(ctx, keep, building) })
}

// each runs f on every reclaimer, even after one fails.
func (rs reclaimers) each(f func(reclaimer) ([]string, error)) ([]string, error) {
	var keys []string
	var errs []error
	for _, r := range rs {
		k, err := f(r)
		keys = append(keys, k...)
		errs = append(errs, err)
	}
	return keys, errors.Join(errs...)
}

// hasStack reports whether any of the run's repos runs a stack.
func hasStack(o cli.RunOptions, lanes []cli.RunOptions) bool {
	return slices.ContainsFunc(append([]cli.RunOptions{o}, lanes...), func(r cli.RunOptions) bool { return len(r.Compose) > 0 })
}

// ticketRepos is each planned ticket's repo, for the scheduler to record.
func ticketRepos(p plan.Plan) map[string]string {
	out := map[string]string{}
	for _, e := range p.Tickets {
		if e.Repo != "" {
			out[e.Key] = e.Repo
		}
	}
	return out
}

// builderNeeds are what a builder needs from its runtime: the hub, and the
// rules the hooks enforce (or their fallbacks).
func builderNeeds() []runtime.Capability {
	return []runtime.Capability{runtime.Resume, runtime.HubTools, runtime.EditGuard, runtime.MidTurnMessages, runtime.StopGuard}
}

// build makes the scheduler's real dependencies for one run, and returns the
// runner every agent runs on, whose live turns resource readings follow. afm
// is the path of afm itself, which the CLI starts as each agent's hub and
// hooks.
func build(o cli.RunOptions, p pack.Pack, tr tracker.Tracker, st *store.Store, runID int64, afm string) (scheduler.Deps, *claudecli.Runner, error) {
	return buildLogged(o, p, tr, st, runID, afm, nil, nil, github.NewPool(github.Config{Reuse: true}), slog.New(slog.NewTextHandler(os.Stderr, nil)))
}

// buildLogged is build with a lane for each of lanes, the run's other
// repos, each named by named's shapes for its repo (nil for the pack's),
// on gh's GitHub clients, logging to log.
func buildLogged(o cli.RunOptions, p pack.Pack, tr tracker.Tracker, st *store.Store, runID int64, afm string, lanes []cli.RunOptions,
	named func(repo string) naming.Shapes, gh *github.Pool, log *slog.Logger) (scheduler.Deps, *claudecli.Runner, error) {
	runner, err := claudecli.New(runnerConfig(o.Model, o.TimeCap, o.UsageMax, p))
	if err != nil {
		return scheduler.Deps{}, nil, err //nolint:wrapcheck // configuration errors read on their own
	}
	if named == nil {
		named = func(string) naming.Shapes { return p.Git }
	}
	o = withPackGate(o, p)
	deps, err := buildOn(runner, o, lanes, p.Git, named, tr, st, runID, afm, gh, imageGuards{pack: p, docker: sandbox.CLI()}, log)
	if g, ok := deps.Capacity.(*capacity.Gate); ok {
		withStack(g, o, p, st)
	}
	return deps, runner, err
}

// runTuner is how a run started from a project takes changes to its
// settings while it builds; a run started from flags alone has none.
func runTuner(ctx context.Context, st *store.Store, run int64, o cli.RunOptions, p pack.Pack, runner *claudecli.Runner,
	deps scheduler.Deps) (func(context.Context) (scheduler.Tuning, error), error) {
	if o.ProjectName == "" {
		return nil, nil
	}
	gates, err := runGates(deps)
	if err != nil {
		return nil, err
	}
	room, ok := deps.Capacity.(*capacity.Gate)
	if !ok {
		return nil, errors.New("the run's capacity checks cannot take new settings")
	}
	return projectTuner(ctx, st, o, p, liveParts{runner: runner, gates: gates, room: room, st: st, run: run}, deps.Log)
}

// runGates are the review gates of every repo of the run, which all take
// the run's new review settings.
func runGates(deps scheduler.Deps) ([]*review.Gate, error) {
	all := []scheduler.Gate{deps.Gate}
	for _, name := range slices.Sorted(maps.Keys(deps.Lanes)) {
		all = append(all, deps.Lanes[name].Gate)
	}
	out := make([]*review.Gate, 0, len(all))
	for _, g := range all {
		rg, ok := g.(*review.Gate)
		if !ok {
			return nil, errors.New("the run's review gate cannot take new settings")
		}
		out = append(out, rg)
	}
	return out, nil
}

// liveParts are a run's pieces that take new settings while it builds.
type liveParts struct {
	runner *claudecli.Runner
	gates  []*review.Gate
	room   *capacity.Gate
	// st and run record the run's plan usage limits as they change; nil
	// records none.
	st  *store.Store
	run int64
}

func (l liveParts) SetTimeCap(d time.Duration) error { return l.runner.SetTimeCap(d) } //nolint:wrapcheck // its errors say what is wrong
func (l liveParts) SetLimits(rounds int, checkTimeout time.Duration) {
	for _, g := range l.gates {
		g.SetLimits(rounds, checkTimeout)
	}
}
func (l liveParts) SetMaxSandbox(n int) { l.room.SetMaxSandbox(n) }
func (l liveParts) SetMachineLimits(loadCap float64, memoryFloorMB int, cpuIdleFloor float64) {
	l.room.SetMachineLimits(loadCap, memoryFloorMB, cpuIdleFloor)
}

// SetUsageLimits holds both the runner and the capacity checks to the new
// limits, zero being the default for each, and records them as the run's,
// which the resources page and the inbox show.
func (l liveParts) SetUsageLimits(ctx context.Context, usageMax, weeklyCap float64) error {
	l.room.SetUsageLimits(usageMax, weeklyCap)
	if err := l.runner.SetUsageMax(cmp.Or(usageMax, capacity.DefaultUsageMax)); err != nil {
		return err //nolint:wrapcheck // its errors say what is wrong
	}
	if l.st == nil {
		return nil
	}
	lim := capacity.Limits{UsageMax: usageMax, WeeklyCap: weeklyCap}.WithDefaults(1)
	return l.st.SetRunLimits(ctx, l.run, lim.UsageMax, lim.WeeklyCap) //nolint:wrapcheck // store errors say what failed
}

// Branch names and pull request titles take the pack's shapes, so they
// pass the repo's own naming checks.
// lanes are the run's other repos, each built and shipped in its own lane
// and named by named's shapes for its repo. images looks at each repo's
// check-runner image before its stacks start; the zero value looks at none.
func buildOn(runner *claudecli.Runner, o cli.RunOptions, lanes []cli.RunOptions, shapes naming.Shapes, named func(string) naming.Shapes,
	tr tracker.Tracker, st *store.Store, runID int64, afm string, gh *github.Pool, images imageGuards, log *slog.Logger) (scheduler.Deps, error) {
	agents, err := agentDriver(runner, o, st, runID, afm, log)
	if err != nil {
		return scheduler.Deps{}, err
	}
	parts, err := buildRepo(o, runName(runID), agents, shapes, tr, st, runID, gh, images, log)
	if err != nil {
		return scheduler.Deps{}, err
	}
	others, err := buildLanes(runner, o, lanes, named, tr, st, runID, afm, gh, images, log)
	if err != nil {
		return scheduler.Deps{}, err
	}
	// The run's architect takes its turns on the same driver as builders,
	// so it has the hub's tools under its own token.
	repo, err := filepath.Abs(o.Repo)
	if err != nil {
		return scheduler.Deps{}, fmt.Errorf("find the repo: %w", err)
	}
	dirs, err := laneDirs(o.GitHubRepo, repo, lanes)
	if err != nil {
		return scheduler.Deps{}, err
	}
	var addDirs []string
	for _, l := range lanes {
		addDirs = append(addDirs, dirs[l.GitHubRepo])
	}
	arch, err := plan.NewArchitect(agents, st, plan.ArchitectConfig{RunID: runID, Dir: repo, AddDirs: addDirs, Args: runArchitectArgs()})
	if err != nil {
		return scheduler.Deps{}, err //nolint:wrapcheck // as above
	}
	// The DB agent starts no turn until a claim on a surface it owns, or a
	// branch changing one, needs it: a plan with no DB-owned surface never
	// starts it. It reads each repo's migrations in that repo.
	db, err := plan.NewDB(agents, st, plan.DBConfig{RunID: runID, Dir: repo, RepoDirs: dirs, Args: runArchitectArgs()})
	if err != nil {
		return scheduler.Deps{}, err //nolint:wrapcheck // as above
	}
	return scheduler.Deps{
		Tracker: tr, Sandboxes: parts.sbx, Builder: agents, Gate: parts.gate, Shipper: parts.pub, Store: st, Surfaces: st, Architect: arch,
		DB: db, Schema: parts.pc, Pushes: parts.pc, Bases: parts.sbx, CI: parts.gh, Reviews: parts.gh, PRFiles: parts.gh, Reworks: st, Commits: parts.commits, Decisions: st, Questions: st, Lanes: others,
		Packages: golist.Repo{Dir: repo},
		Capacity: capacityGate(o, runner, usageProbe{runner: runner, st: st, runID: runID}, log, goruntime.NumCPU()),
		Repairs:  repairGate{st: st, runID: runID}, Builders: st, Log: log,
		BlockerPRs: blockerPRs{st: st, runID: runID, gh: gh},
		// A blocker merged outside this server counts as done.
		MergedBlockers: mergedBlockersOf(o, lanes, tr, st, gh),
		Ledger:         st, RequestNotes: arch,
	}, nil
}

// mergedBlockersOf looks for blockers merged on GitHub in the run's repos,
// each into its own base branch.
func mergedBlockersOf(o cli.RunOptions, lanes []cli.RunOptions, tr tracker.Tracker, st *store.Store, gh *github.Pool) mergedBlockers {
	bases := map[string]string{o.GitHubRepo: o.Base}
	for _, l := range lanes {
		bases[l.GitHubRepo] = l.Base
	}
	return mergedBlockers{st: st, tr: tr, main: o.GitHubRepo, bases: bases,
		open: func(repo string) (mergeFinder, error) { return gh.Client(repo) }}
}

// stackFrom is the repo's Compose stack, or nil when it has none. Setup runs
// through sh so the operator can write it as on a command line.
func stackFrom(o cli.RunOptions) *sandbox.Stack {
	if len(o.Compose) == 0 {
		return nil
	}
	st := &sandbox.Stack{Files: o.Compose, SetupService: o.SetupService}
	if o.Setup != "" {
		st.Setup = []string{"sh", "-c", o.Setup}
	}
	if o.StackImage != "" {
		st.Runner = &sandbox.Runner{Image: o.StackImage, Egress: o.StackEgress}
		st.TestCommand, st.CheckTimeout = o.StackTestCommand, o.CheckTimeout
		st.SetupChecks = slices.Clone(o.StackSetupChecks)
	}
	return st
}

// stackChecker runs one command in a ticket's stack. *sandbox.Manager is
// one.
type stackChecker interface {
	StackCheck(ctx context.Context, key, name, command, by string, timeout time.Duration) (sandbox.CheckRun, error)
}

// inStack is how the review gate runs its in-stack checks: as the gate,
// recorded on the ticket.
type inStack struct{ m stackChecker }

func (s inStack) RunInStack(ctx context.Context, key, name, command string, timeout time.Duration) (sandbox.CheckRun, error) {
	return s.m.StackCheck(ctx, key, name, command, "gate", timeout) //nolint:wrapcheck // sandbox errors name the ticket
}

// recordStack puts what happens to each ticket's stack, and what its review
// gate found, on the run's event stream, where GET /tickets/{key}, GET
// /resources and the UI's ticket page read it.
func recordStack(st *store.Store, runID int64, log *slog.Logger) func(ctx context.Context, key, kind, body string) {
	return func(ctx context.Context, key, kind, body string) {
		// A check cancelled as the server stops is still recorded.
		_, err := st.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: runID, Kind: kind, Subject: key, Body: body})
		if err != nil && log != nil {
			log.Warn("record stack event", "ticket", key, "kind", kind, "err", err)
		}
	}
}

// agentDriver runs agents on the operator's own Claude CLI, each turn with
// the hub's tools and afm's hooks under a token issued for it.
func agentDriver(runner *claudecli.Runner, o cli.RunOptions, st *store.Store, runID int64, afm string, log *slog.Logger) (*runtime.Driver, error) {
	servers, err := runPackServers(o, log)
	if err != nil {
		return nil, err
	}
	adapter, err := claudecli.NewAdapter(runner, claudecli.HubConfig{
		RunID: runID, Tokens: st, TokenEnv: cli.HubTokenEnv,
		MCPConfig:      func(token string) ([]byte, error) { return HubMCPConfig(afm, o.Store, runID, token) },
		HookCommand:    hookCommand(afm, o.Store, runID, o.TestCommand, referenceRoot(o.Store), o.GateTools),
		ToolTimeout:    hubToolTimeout(o),
		BuilderServers: servers.builder,
		GateServers:    servers.gate,
		HookLogEnv:     cli.HookLogEnv,
		GrantedEnv:     cli.HookGrantedEnv,
		Log:            log,
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	d, err := runtime.NewDriver(adapter, st, runtime.DriverConfig{RunID: runID, Needs: builderNeeds(), Log: log})
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return d, nil
}

// withDefaults fills in the paths under ~/.afm that were not given.
func withDefaults(o cli.RunOptions, home string) cli.RunOptions {
	if o.Store == "" {
		o.Store = filepath.Join(home, ".afm", "afm.db")
	}
	// Hooks and the hub run in each agent's worktree, so the path they are
	// given must not depend on the directory.
	if abs, err := filepath.Abs(o.Store); err == nil {
		o.Store = abs
	}
	if o.Worktrees == "" {
		name := "repo"
		if abs, err := filepath.Abs(o.Repo); err == nil {
			name = filepath.Base(abs)
		}
		o.Worktrees = filepath.Join(home, ".afm", "worktrees", name)
	}
	return o
}

// reportUpdate says what self-update did, and whether the binary it
// installed carries the web UI.
func reportUpdate(w io.Writer, out release.Outcome) error {
	if !out.Installed {
		_, err := fmt.Fprintf(w, "afm %s is the newest release; nothing to install.\n", out.To)
		return err //nolint:wrapcheck // a failed write to the terminal needs no context
	}
	ui := "with the web UI"
	if !out.UI {
		ui = "without the web UI (--no-ui): afm serve offers the API alone"
	}
	_, err := fmt.Fprintf(w, "Installed afm %s at %s (was %s), %s. CI passed on its commit.\n", out.To, out.Path, out.From, ui)
	return err //nolint:wrapcheck // as above
}
