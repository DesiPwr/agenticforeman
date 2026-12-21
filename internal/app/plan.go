package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/linear"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// architectArgs let the architect read the repo and nothing more: it decides,
// and the conductor acts.
func architectArgs() []string {
	return []string{
		"--permission-mode", "dontAsk",
		"--allowedTools", "Read,Grep,Glob,Bash(git log *),Bash(git show *)",
	}
}

// runArchitectArgs are architectArgs plus the hub's tools: during a run the
// architect freezes contracts and decides lease claims through them.
func runArchitectArgs() []string {
	return []string{
		"--permission-mode", "dontAsk",
		"--allowedTools", "mcp__afm,Read,Grep,Glob,Bash(git log *),Bash(git show *)",
	}
}

// ErrRefused is wrapped when afm will not do what was asked because of the
// state its records are in, such as a run with no approved plan. Asking again
// once that state changes succeeds.
var ErrRefused = errors.New("refused")

// readyLister lists a project's tickets. *linear.Client is one.
type readyLister interface {
	ListReady(ctx context.Context, q tracker.Query) (tracker.ReadySet, error)
}

// Plan does `afm plan` with the operator's environment and no pack.
func Plan(ctx context.Context, o cli.PlanOptions, w io.Writer) error {
	return planWith(ctx, o, pack.Default(), os.Getenv, nil, w)
}

// planWith does `afm plan` with the tracker p names, waiting on lim's
// Linear rate limit (nil for one of its own), and the architect following
// p's rules.
func planWith(ctx context.Context, o cli.PlanOptions, p pack.Pack, getenv func(string) string, lim *linear.Limiter, w io.Writer) error {
	// With no pack, the tickets are the plan's own repository's issues.
	p = p.ForRepo(o.GitHubRepo, o.Team)
	if o.Store == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("find home directory: %w", err)
		}
		o.Store = filepath.Join(home, ".afm", "afm.db")
	}
	if o.Mode != cli.PlanMake {
		open := func() (foundationTracker, error) {
			tr, err := openSharedTracker(p, getenv, lim)
			if err != nil {
				return nil, err
			}
			ft, ok := tr.(foundationTracker)
			if !ok {
				return nil, errors.New("the pack's tracker cannot rewrite a ticket's criteria")
			}
			return ft, nil
		}
		return readPlan(ctx, o, p, open, w)
	}
	tr, err := openSharedTracker(p, getenv, lim)
	if err != nil {
		return err
	}
	runner, err := claudecli.New(runnerConfig(o.Model, o.TimeCap, o.UsageMax, p))
	if err != nil {
		return err //nolint:wrapcheck // configuration errors read on their own
	}
	st, err := openStore(ctx, o.Store)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	if o, err = planRecipe(o, p, w); err != nil {
		return err
	}
	r, made, err := makePlan(ctx, st, o, namesFrom(p, getenv, o.Store), tr, runner, w)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, denyText(p, runRepos(r, made)))
	return err //nolint:wrapcheck // a failed write to the terminal needs no context
}

func openStore(ctx context.Context, path string) (*store.Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create store directory: %w", err)
	}
	return store.Open(ctx, path) //nolint:wrapcheck // store errors name the file already
}

// makePlan records a planned run for the project, has the architect plan its
// tickets, and prints the plan for a person to approve. A plan that fails
// leaves its run stopped, so afm run never picks it up. The plan's naming
// shapes come from the repo's CLAUDE.md files, then names.
func makePlan(ctx context.Context, st *store.Store, o cli.PlanOptions, names planNames, tr readyLister, rt plan.Runner,
	w io.Writer) (store.Run, plan.Plan, error) {
	set, err := listToPlan(ctx, st, o, tr)
	if err != nil {
		return store.Run{}, plan.Plan{}, err
	}
	tickets, left := planTickets(set), leftOut(o.Tickets, set)
	kept, err := leaveOut(ctx, st, tickets, left)
	if err != nil {
		return store.Run{}, plan.Plan{}, err
	}
	tickets, left = kept.tickets, kept.left
	if len(o.Tickets) > 0 && len(tickets) == 0 {
		return store.Run{}, plan.Plan{}, fmt.Errorf("none of the picked tickets can be planned: %s: %w", heldText(left), ErrRefused)
	}
	epic, err := takesEpic(ctx, tr, o, tickets)
	if err != nil {
		return store.Run{}, plan.Plan{}, err
	}
	// Every ticket is built in one of the run's repos, told before any
	// agent runs.
	if tickets, err = plan.AssignRepos(tickets, planRepos(o)); err != nil {
		return store.Run{}, plan.Plan{}, fmt.Errorf("%w: %w", err, ErrRefused)
	}
	repo, err := filepath.Abs(o.Repo)
	if err != nil {
		return store.Run{}, plan.Plan{}, fmt.Errorf("find the repo: %w", err)
	}
	others, err := planOtherRepos(o)
	if err != nil {
		return store.Run{}, plan.Plan{}, err
	}
	// Each repo's base is told, and checked, before a run is recorded: a
	// plan on a branch the repo lacks is never approved.
	base, err := resolveBase(ctx, o.GitHubRepo, repo, o.Remote, o.Base)
	if err != nil {
		return store.Run{}, plan.Plan{}, err
	}
	if err := resolveOtherBases(ctx, st, o.OtherRepos, others); err != nil {
		return store.Run{}, plan.Plan{}, err
	}
	r, err := st.CreateRun(ctx, store.Run{Epic: o.Project, StartedBy: o.By, State: store.RunPlanned, Version: o.Version, Repo: o.GitHubRepo,
		BuilderAllow: strings.Join(o.BuilderAllow, "\n")})
	if err != nil {
		return store.Run{}, plan.Plan{}, fmt.Errorf("record run: %w", err)
	}
	if err := keepPlanStart(ctx, st, r, o); err != nil {
		return store.Run{}, plan.Plan{}, errors.Join(err, st.SetRunState(context.WithoutCancel(ctx), r.ID, store.RunStopped))
	}
	dirs := planDirs{own: repo, base: base, project: o.ProjectName, others: others, name: o.RepoName, description: o.RepoDescription, stack: o.RepoStack}
	p, err := planRun(ctx, st, r, dirs, o.By, names, rt, picked{keys: o.Tickets, left: left, epic: epic}, filingFor(tr, o, kept.splits), tickets)
	if err != nil {
		return store.Run{}, plan.Plan{}, errors.Join(err, planFailed(ctx, st, r.ID, err))
	}
	if err := planMade(ctx, st, r, p, o.Server, w); err != nil {
		return store.Run{}, plan.Plan{}, err
	}
	if err := afterPlan(ctx, st, o, r, p, tr, toRunReady(o, set, tickets)); err != nil {
		return store.Run{}, plan.Plan{}, err
	}
	return r, p, nil
}

// afterPlan readies run r's planned tickets in the tracker and the store: a
// ticket QA failed since its last merge is a QA rework, whoever moved it
// back to ready, and a ticket in another state than its run
// lists goes there, so the run builds it.
func afterPlan(ctx context.Context, st *store.Store, o cli.PlanOptions, r store.Run, p plan.Plan, tr readyLister, move []string) error {
	if err := planQAReworks(ctx, st, r, p, tr, o.QAFailedState, o.DoneState); err != nil {
		return err
	}
	return moveToRunReady(ctx, o, tr, move)
}

// planMade prints run r's new plan p and supersedes what its tickets were
// held for before. server is the server it is made on, whose workers count
// toward its peak.
func planMade(ctx context.Context, st *store.Store, r store.Run, p plan.Plan, server string, w io.Writer) error {
	if err := writePlan(ctx, st, r, p, server, w); err != nil {
		return err
	}
	return supersedePlanned(ctx, st, r, p)
}

// planFailed records why run runID's plan failed, for its plan page, and
// stops the run, so afm run never picks it up.
func planFailed(ctx context.Context, st *store.Store, runID int64, cause error) error {
	ctx = context.WithoutCancel(ctx)
	_, err := st.AppendEvent(ctx, store.Event{RunID: runID, Kind: EventPlanFailed, Subject: planSubject, Body: cause.Error()})
	return errors.Join(err, st.SetRunState(ctx, runID, store.RunStopped))
}

// supersedePlanned supersedes the held entries of each ticket p plans in
// run r: a ticket planned again is a newer attempt at it, so where it was
// held before is no longer what needs a person.
func supersedePlanned(ctx context.Context, st *store.Store, r store.Run, p plan.Plan) error {
	for _, e := range p.Tickets {
		if err := supersedeHeld(ctx, st, e.Key, r.ID, "afm", fmt.Sprintf("planned again in run %d", r.ID)); err != nil {
			return err
		}
	}
	return nil
}

// planRepos are the repos a planned run holds, owner/name: its GitHub repo
// then its other repos, none when it names no GitHub repo.
func planRepos(o cli.PlanOptions) []string {
	if o.GitHubRepo == "" {
		return nil
	}
	out := []string{o.GitHubRepo}
	for _, r := range o.OtherRepos {
		out = append(out, r.GitHubRepo)
	}
	return out
}

// picked is the keys a plan of picked tickets was asked for, and those of
// them left out and why; both empty for a project's plan.
type picked struct {
	keys []string
	left []plan.HeldTicket
	// epic is set when the plan is of the epic's whole set (see takesEpic).
	epic bool
}

// planOtherRepos are the clones of the plan's repos besides its own, made
// absolute; none for a plan of one repo.
func planOtherRepos(o cli.PlanOptions) ([]plan.Repo, error) {
	var out []plan.Repo
	for _, r := range o.OtherRepos {
		dir, err := filepath.Abs(r.Repo)
		if err != nil {
			return nil, fmt.Errorf("find the repo of %s: %w", r.GitHubRepo, err)
		}
		out = append(out, plan.Repo{GitHubRepo: r.GitHubRepo, Dir: dir, Project: r.Project, Name: r.Name, Description: r.Description, Stack: r.Stack})
	}
	return out, nil
}

// planDirs are the clones a plan reads: the run's own repo's, and its other
// repos'.
type planDirs struct {
	own     string
	base    string // the run's own repo's base branch
	project string // the kept project the run's own repo's options come from
	others  []plan.Repo
	// name, description and stack say what the run's own repo is called,
	// what it holds and what it is built with.
	name, description, stack string
}

// planFiling is where the tickets a split makes are filed: the tracker,
// when it can create tickets, in the run's team and ready status.
// earlier are the splits earlier plans recorded for tickets left out as
// already split, which the plan keeps.
type planFiling struct {
	filer       plan.TicketFiler
	team, ready string
	earlier     []plan.Split
}

// filingFor is how a plan with tr files its splits: through tr when it can
// create, link and comment, else not at all, so no split is offered. The
// earlier splits are kept whatever tr can do.
func filingFor(tr readyLister, o cli.PlanOptions, earlier []plan.Split) planFiling {
	f, _ := tr.(plan.TicketFiler)
	return planFiling{filer: f, team: o.Team, ready: o.ReadyState, earlier: earlier}
}

// resolveOtherBases sets the base of each of the run's other repos in
// others, read as the run's lanes read it: the --with-repo base, else that
// repo's saved project's, else the repo's default branch. So the run never
// finds a base its plan did not.
func resolveOtherBases(ctx context.Context, st *store.Store, given []api.RepoOptions, others []plan.Repo) error {
	if len(given) == 0 {
		return nil
	}
	projects, err := repoProjects(ctx, st)
	if err != nil {
		return err
	}
	for i, r := range given {
		kept := projects[strings.ToLower(strings.TrimSpace(r.GitHubRepo))]
		remote, base := cmp.Or(r.Remote, kept.Remote), cmp.Or(r.Base, kept.Base)
		if others[i].Base, err = resolveBase(ctx, r.GitHubRepo, others[i].Dir, remote, base); err != nil {
			return err
		}
	}
	return nil
}

// withPlanBase is o building on the base its approved plan recorded.
func withPlanBase(ctx context.Context, o cli.RunOptions, approved plan.Plan) (cli.RunOptions, error) {
	base, err := runBase(ctx, o.GitHubRepo, o.Repo, o.Remote, o.Base, approved.Base)
	if err != nil {
		return cli.RunOptions{}, err
	}
	o.Base = base
	return o, nil
}

// runBase is the base a run builds repo on: the one its approved plan
// recorded, which a different one given refuses, so the person plans
// again. A plan saved before bases were recorded takes the one given, else
// the repo's default branch.
func runBase(ctx context.Context, repo, dir, remote, given, planned string) (string, error) {
	if err := checkClone(ctx, repo, dir, remote); err != nil {
		return "", err
	}
	switch {
	case planned != "" && given != "" && given != planned:
		return "", fmt.Errorf("%s: the run gives base %q but its approved plan builds on %q; plan again with --base %s: %w",
			repo, given, planned, given, ErrRefused)
	case planned != "":
		return planned, nil
	case given != "":
		return given, nil
	}
	return resolveBase(ctx, repo, dir, remote, "")
}

// checkClone refuses the clone at dir unless its remote is GitHub repo
// repo: a plan read from, or worktrees made from, another repo's clone
// would build and push that repo's code. A run with no GitHub repo has
// nothing to check.
func checkClone(ctx context.Context, repo, dir, remote string) error {
	if repo == "" {
		return nil
	}
	if err := github.CheckRemote(ctx, dir, cmp.Or(remote, "origin"), repo); err != nil {
		return fmt.Errorf("%w: %w", err, ErrRefused)
	}
	return nil
}

// resolveBase is the base branch of repo, cloned at dir: base when it is
// on the remote, else the remote's default branch. One the remote lacks,
// or a default that cannot be told, is refused, naming the repo, as is a
// clone whose remote is another repo.
func resolveBase(ctx context.Context, repo, dir, remote, base string) (string, error) {
	if err := checkClone(ctx, repo, dir, remote); err != nil {
		return "", err
	}
	got, err := sandbox.ResolveBase(ctx, dir, cmp.Or(remote, "origin"), base)
	if err != nil {
		return "", fmt.Errorf("%s: %w: %w", cmp.Or(repo, dir), err, ErrRefused)
	}
	return got, nil
}

func planRun(ctx context.Context, st *store.Store, r store.Run, dirs planDirs, owner string, names planNames, rt plan.Runner,
	pk picked, filing planFiling, tickets []plan.Ticket) (plan.Plan, error) {
	// The architect reads every repo of the run, whichever it plans.
	addDirs := make([]string, len(dirs.others))
	for i, o := range dirs.others {
		addDirs[i] = o.Dir
	}
	// Planning has no driver, so the architect's turns are recorded here.
	arch, err := plan.NewArchitect(runtime.NewMetered(rt, st, r.ID, nil), st,
		plan.ArchitectConfig{RunID: r.ID, Dir: dirs.own, AddDirs: addDirs, Args: architectArgs(), Owner: owner})
	if err != nil {
		return plan.Plan{}, err //nolint:wrapcheck // configuration errors read on their own
	}
	record, err := earlierRecord(ctx, st, r)
	if err != nil {
		return plan.Plan{}, err
	}
	claims, err := surfaceRecord(ctx, st, r.Repo, r.ID)
	if err != nil {
		return plan.Plan{}, err
	}
	// The foundation proposal reads the cap the run starts with and the
	// splits the operator declined before.
	builders, _, err := allowedAgents(ctx, st, r.ID)
	if err != nil {
		return plan.Plan{}, err
	}
	declined, err := declinedFoundations(ctx, st, tickets)
	if err != nil {
		return plan.Plan{}, err
	}
	pl, err := plan.NewPlanner(arch, st, plan.PlannerConfig{RunID: r.ID, Epic: r.Epic, Repo: dirs.own, GitHubRepo: r.Repo, OtherRepos: dirs.others, Project: dirs.project, Base: dirs.base,
		Home: names.home, Pack: names.pack, Picked: pk.keys, LeftOut: pk.left, TakesEpic: pk.epic, References: names.refs, ReferenceRoot: names.refRoot,
		Name: dirs.name, Description: dirs.description, Stack: dirs.stack, Filer: filing.filer, Team: filing.team, ReadyState: filing.ready, Splits: filing.earlier,
		SharedAppend: names.sharedAppend, Record: record, SurfaceRecord: claims, NoPack: names.noPack,
		Builders: builders, FoundationChain: names.foundationChain, DeclinedFoundations: declined})
	if err != nil {
		return plan.Plan{}, err //nolint:wrapcheck // as above
	}
	return pl.Plan(ctx, tickets) //nolint:wrapcheck // plan errors say which step failed
}

// planTickets are the tickets to plan: those ready now, and those waiting on
// blockers, which become their dependencies. Tickets a person must fix first
// are left out; the scheduler holds them. Blockers closed without their
// work done are carried so the plan says they hold it no longer.
func planTickets(set tracker.ReadySet) []plan.Ticket {
	out := make([]plan.Ticket, 0, len(set.Ready)+len(set.Blocked))
	for _, t := range set.Ready {
		out = append(out, plan.Ticket{Key: t.Key, Title: t.Title, Project: t.Project, Description: t.Description,
			ClosedBlockers: set.Closed[t.Key]})
	}
	for _, b := range set.Blocked {
		out = append(out, plan.Ticket{Key: b.Key, Title: b.Title, Project: b.Project, Description: b.Description, DependsOn: b.By,
			ClosedBlockers: set.Closed[b.Key]})
	}
	return out
}

// leftOut is, for a plan of picked tickets, each one not planned and why:
// held for a person, or left out by the tracker. A project's plan has none.
func leftOut(keys []string, set tracker.ReadySet) []plan.HeldTicket {
	if len(keys) == 0 {
		return nil
	}
	var out []plan.HeldTicket
	for _, h := range append(slices.Clone(set.Held), set.LeftOut...) {
		out = append(out, plan.HeldTicket{Key: h.Key, Reason: h.Reason})
	}
	return out
}

// leaveOutStale moves to left, with why, each ticket carrying a requirement
// clause not at its document's latest version: built now, it would build
// the old wording. A project's plan leaves them out too.
func leaveOutStale(ctx context.Context, st *store.Store, tickets []plan.Ticket, left []plan.HeldTicket) ([]plan.Ticket, []plan.HeldTicket, error) {
	keys := make([]string, len(tickets))
	for i, t := range tickets {
		keys[i] = t.Key
	}
	stale, err := staleHeld(ctx, st, keys)
	if err != nil || len(stale) == 0 {
		return tickets, left, err
	}
	keep := make([]plan.Ticket, 0, len(tickets))
	for _, t := range tickets {
		if why, ok := stale[t.Key]; ok {
			left = append(left, plan.HeldTicket{Key: t.Key, Reason: why})
			continue
		}
		keep = append(keep, t)
	}
	return keep, left, nil
}

// leftOutSet is what planning leaves out before the architect turns: the
// tickets to plan, those left out and why, and the splits recorded for
// the tickets left out as already split.
type leftOutSet struct {
	tickets []plan.Ticket
	left    []plan.HeldTicket
	splits  []plan.Split
}

// leaveOut moves to left, with why, the tickets no plan may build now:
// those carrying stale requirement clauses and those already split, whose
// recorded splits come back for the planner to keep.
func leaveOut(ctx context.Context, st *store.Store, tickets []plan.Ticket, left []plan.HeldTicket) (leftOutSet, error) {
	tickets, left, err := leaveOutStale(ctx, st, tickets, left)
	if err != nil {
		return leftOutSet{}, err
	}
	return leaveOutSplit(ctx, st, tickets, left)
}

// leaveOutSplit moves to left each ticket an earlier plan split into one
// ticket per repo, naming its parts. The split ticket stays in the
// tracker's ready status, so without this every later plan would ask the
// architect again and file its parts a second time; the parts, ready with
// their Repo: lines, are planned instead, with the recorded split, so the
// contract between them holds as when it was made.
func leaveOutSplit(ctx context.Context, st *store.Store, tickets []plan.Ticket, left []plan.HeldTicket) (leftOutSet, error) {
	out := leftOutSet{tickets: make([]plan.Ticket, 0, len(tickets)), left: left}
	for _, t := range tickets {
		evs, err := st.SubjectEventsAnyRun(ctx, t.Key, plan.EventTicketSplit)
		if err != nil {
			return leftOutSet{}, err //nolint:wrapcheck // the store says what it was reading
		}
		if len(evs) == 0 {
			out.tickets = append(out.tickets, t)
			continue
		}
		var s plan.Split
		if err := json.Unmarshal([]byte(evs[len(evs)-1].Body), &s); err != nil {
			return leftOutSet{}, fmt.Errorf("read the split of %s: %w", t.Key, err)
		}
		out.left = append(out.left, plan.HeldTicket{Key: t.Key, Reason: "already " + plan.SplitHeld(s)})
		out.splits = append(out.splits, s)
	}
	return out, nil
}

func heldText(hs []plan.HeldTicket) string {
	parts := make([]string, len(hs))
	for i, h := range hs {
		parts[i] = h.Key + ": " + h.Reason
	}
	return strings.Join(parts, "; ")
}

// writePlan prints run r's plan p. Its expected peak counts the conductor's
// builders and the slots of the online workers serving server, as the plan
// view does; "" is a server started without a name.
func writePlan(ctx context.Context, st *store.Store, r store.Run, p plan.Plan, server string, w io.Writer) error {
	saved, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	ds, err := st.ListDecisions(ctx, r.ID)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	builders, _, err := allowedAgents(ctx, st, r.ID)
	if err != nil {
		return err
	}
	workers, err := onlineWorkerSlots(ctx, st, cmp.Or(server, unnamedServer))
	if err != nil {
		return err
	}
	par := p.Parallelism(capacity.TotalSlots(builders, workers))
	_, err = io.WriteString(w, plan.Format(r, p, saved, ds)+plan.ParallelismText(par)+plan.FoundationText(p))
	return err //nolint:wrapcheck // a failed write to the terminal needs no context
}

// readPlan shows or approves the project's plan in the repo. Approval acts on
// the plan afm run would build, the latest planned run, found as approvedRun
// finds it, so a run that has started is not approved again. Show also
// prints the plan a run is building. It never creates a store. Approving
// a plan that proposes a foundation splits it out through the tracker
// open gives, or declines it, as o.Split says.
func readPlan(ctx context.Context, o cli.PlanOptions, pk pack.Pack, open func() (foundationTracker, error), w io.Writer) error {
	if _, err := os.Stat(o.Store); errors.Is(err, os.ErrNotExist) {
		return noPlan(o, w)
	}
	st, err := store.Open(ctx, o.Store)
	if err != nil {
		return err //nolint:wrapcheck // store errors name the file already
	}
	defer func() { _ = st.Close() }()
	latest := st.LatestShownRun
	if o.Mode == cli.PlanApprove {
		latest = st.LatestPlannedRun
	}
	r, err := latest(ctx, o.Project, o.GitHubRepo)
	if errors.Is(err, store.ErrNotFound) {
		return noPlan(o, w)
	}
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	saved, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	if o.Mode == cli.PlanApprove {
		if err := refuseSuperseded(ctx, st, r, saved, o.PlanAge); err != nil {
			return err
		}
		said, err := decideFoundation(ctx, st, open, r, o.Split)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, said); err != nil {
			return err //nolint:wrapcheck // a failed write to the terminal needs no context
		}
		return approve(ctx, st, r, o.By, w)
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return err //nolint:wrapcheck // plan errors say what failed
	}
	if err := writePlan(ctx, st, r, p, o.Server, w); err != nil {
		return err
	}
	_, err = io.WriteString(w, denyText(pk, runRepos(r, p)))
	return err //nolint:wrapcheck // a failed write to the terminal needs no context
}

func noPlan(o cli.PlanOptions, w io.Writer) error {
	if o.Mode == cli.PlanApprove {
		return fmt.Errorf("%s in %s has no plan waiting to build; make one with afm plan --project %q --team <team> --github-repo %s: %w",
			o.Project, o.GitHubRepo, o.Project, o.GitHubRepo, ErrRefused)
	}
	_, err := fmt.Fprintf(w, "No plan waiting to build for %s in %s. Make one with afm plan --project %q --team <team> --github-repo %s.\n",
		o.Project, o.GitHubRepo, o.Project, o.GitHubRepo)
	return err //nolint:wrapcheck // a failed write to the terminal needs no context
}

// refuseSuperseded refuses a waiting plan that is superseded, as the UI
// shows it, saying why and how to plan again. An approved plan is not. age
// is the server's plan age, zero for DefaultPlanAge.
func refuseSuperseded(ctx context.Context, st *store.Store, r store.Run, saved store.Plan, age time.Duration) error {
	if saved.Approved() {
		return nil
	}
	why, err := supersededBy(ctx, st, r, saved, time.Now(), cmp.Or(age, DefaultPlanAge))
	if err != nil || why == "" {
		return err
	}
	return fmt.Errorf("the plan for run %d is superseded (%s), so it is never built; make a new one with afm plan --project %q --github-repo %s: %w",
		r.ID, why, r.Epic, r.Repo, ErrRefused)
}

func approve(ctx context.Context, st *store.Store, r store.Run, by string, w io.Writer) error {
	if err := st.ApprovePlan(ctx, r.ID, by); err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	_, err := fmt.Fprintf(w, "Approved the plan for run %d (%s).\n", r.ID, r.Epic)
	return err //nolint:wrapcheck // as above
}

// patternList names builder patterns kept one per line, for a message.
func patternList(kept string) string {
	if kept == "" {
		return "(none)"
	}
	return strings.ReplaceAll(kept, "\n", ", ")
}

// notSuperseded is r unless its plan is superseded, which afm run never
// builds: then it is refused, or with --auto-approve-plan a new plan is made
// by mk, as when there is none.
func notSuperseded(ctx context.Context, st *store.Store, o cli.RunOptions, r store.Run, mk func(context.Context) (store.Run, error)) (store.Run, error) {
	saved, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		return store.Run{}, err //nolint:wrapcheck // store errors say what failed
	}
	err = refuseSuperseded(ctx, st, r, saved, o.PlanAge)
	if err == nil {
		return r, nil
	}
	if !o.AutoApprovePlan || !errors.Is(err, ErrRefused) {
		return store.Run{}, err
	}
	return mk(ctx)
}

// buildable is r unless its plan is superseded or of other tickets than
// the run asks for; then it is refused, or with --auto-approve-plan
// replaced by a new plan from mk.
func buildable(ctx context.Context, st *store.Store, o cli.RunOptions, r store.Run, mk func(context.Context) (store.Run, error)) (store.Run, error) {
	r, err := notSuperseded(ctx, st, o, r, mk)
	if err != nil {
		return store.Run{}, err
	}
	return samePicked(ctx, st, o, r, mk)
}

// samePicked is r when the run asks for no tickets, or its plan is of
// exactly those it asks for, in any order. Otherwise the plan is refused,
// or with --auto-approve-plan a plan of those tickets is made by mk.
func samePicked(ctx context.Context, st *store.Store, o cli.RunOptions, r store.Run, mk func(context.Context) (store.Run, error)) (store.Run, error) {
	if len(o.Tickets) == 0 {
		return r, nil
	}
	saved, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		return store.Run{}, err //nolint:wrapcheck // store errors say what failed
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return store.Run{}, err //nolint:wrapcheck // plan errors say what failed
	}
	if sameKeys(p.Picked, o.Tickets) {
		return r, nil
	}
	if o.AutoApprovePlan {
		return mk(ctx)
	}
	of := "every ready ticket in " + r.Epic
	if len(p.Picked) > 0 {
		of = strings.Join(p.Picked, ", ")
	}
	return store.Run{}, fmt.Errorf("the plan for run %d is of %s, not the tickets asked for; make one with afm plan --project %q --team %s --github-repo %s --ticket %s "+
		"(or pass --auto-approve-plan): %w", r.ID, of, o.Project, o.Team, o.GitHubRepo, strings.Join(o.Tickets, " --ticket "), ErrRefused)
}

func sameKeys(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// runQuery is where the run finds its tickets: exactly the plan's picked
// tickets, or the project's ready ones, which a plan of the project's whole
// set lists too, so the run sees tickets filed after planning.
func runQuery(o cli.RunOptions, p plan.Plan) tracker.Query {
	q := tracker.Query{Team: o.Team, Project: o.Project, State: o.ReadyState, Keys: p.Picked}
	if p.TakesEpic && o.Project != "" {
		q.Keys = nil
	}
	return q
}

// approvedRun is the run afm run builds: the project's latest planned run,
// whose plan a person approved. With --auto-approve-plan a waiting plan is
// approved, and a project with none is planned first by mk.
func approvedRun(ctx context.Context, st *store.Store, o cli.RunOptions, by string, mk func(context.Context) (store.Run, error)) (store.Run, plan.Plan, error) {
	r, err := st.LatestPlannedRun(ctx, o.Project, o.GitHubRepo)
	switch {
	case errors.Is(err, store.ErrNotFound) && o.AutoApprovePlan:
		if r, err = mk(ctx); err != nil {
			return store.Run{}, plan.Plan{}, err
		}
	case errors.Is(err, store.ErrNotFound):
		return store.Run{}, plan.Plan{}, fmt.Errorf("%s has no plan to build; make one with afm plan --project %q --team %s --github-repo %s, "+
			"check it with afm plan --show --project %[2]q --github-repo %[4]s and approve it with afm plan --approve --project %[2]q --github-repo %[4]s "+
			"(or pass --auto-approve-plan): %[5]w", o.Project, o.Project, o.Team, o.GitHubRepo, ErrRefused)
	case err != nil:
		return store.Run{}, plan.Plan{}, err //nolint:wrapcheck // store errors say what failed
	default:
		if r, err = buildable(ctx, st, o, r, mk); err != nil {
			return store.Run{}, plan.Plan{}, err
		}
	}
	// The builder's added patterns are approved with the plan, so a run may
	// not change them.
	if got := strings.Join(o.BuilderAllow, "\n"); got != r.BuilderAllow {
		return store.Run{}, plan.Plan{}, fmt.Errorf("the plan for run %d was made with builder patterns %s, and this run gives %s; "+
			"start it with the plan's, or make a new plan with the ones it needs: %w",
			r.ID, patternList(r.BuilderAllow), patternList(got), ErrRefused)
	}
	saved, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		return store.Run{}, plan.Plan{}, err //nolint:wrapcheck // as above
	}
	if !saved.Approved() {
		if !o.AutoApprovePlan {
			return store.Run{}, plan.Plan{}, fmt.Errorf("the plan for run %d waits for approval; check it with afm plan --show --project %[2]q --github-repo %[3]s "+
				"and approve it with afm plan --approve --project %[2]q --github-repo %[3]s: %[4]w", r.ID, o.Project, o.GitHubRepo, ErrRefused)
		}
		if err := st.ApprovePlan(ctx, r.ID, by+" (--auto-approve-plan)"); err != nil {
			return store.Run{}, plan.Plan{}, err //nolint:wrapcheck // as above
		}
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return store.Run{}, plan.Plan{}, err //nolint:wrapcheck // plan errors say what failed
	}
	if err := st.SetRunState(ctx, r.ID, store.RunRunning); err != nil {
		return store.Run{}, plan.Plan{}, err //nolint:wrapcheck // as above
	}
	r.State = store.RunRunning
	return r, p, nil
}
