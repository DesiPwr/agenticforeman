package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/linear"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/toolallow"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/commandtracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/githubtracker"
)

// orgTracker is a pack's tracker: the one a run builds from, which can also
// list its statuses for the pack's checks.
type orgTracker interface {
	tracker.Tracker
	tracker.StatusLister
}

// openTracker opens the tracker p names. Only Linear needs LINEAR_API_KEY;
// GitHub goes through the operator's own gh login.
// A Linear client opened here has a rate limit of its own: a server's
// trackers share one with openSharedTracker.
func openTracker(p pack.Pack, getenv func(string) string) (orgTracker, error) {
	return openSharedTracker(p, getenv, nil)
}

// openSharedTracker is openTracker with Linear waiting on lim's rate limit,
// which every Linear client of the server shares, since Linear limits the
// API key, not one client. A nil lim gives the client its own.
func openSharedTracker(p pack.Pack, getenv func(string) string, lim *linear.Limiter) (orgTracker, error) {
	t := p.Tracker
	switch t.Kind {
	case pack.KindLinear:
		key := getenv("LINEAR_API_KEY")
		if key == "" {
			return nil, ErrNoLinearKey
		}
		c := linear.New(linear.Endpoint, key, nil).WithClosed(p.Statuses.Closed)
		if lim != nil {
			c.WithLimiter(lim)
		}
		return c, nil
	case pack.KindFile:
		s := p.Statuses
		// The file tracker's workflow is the pack's statuses, in the order
		// tickets move through them. A team's tickets may sit in others,
		// such as Backlog, which afm reads but never moves a ticket to. The
		// closed ones come last, as a person closes a ticket there.
		var names []string
		for _, n := range slices.Concat([]string{s.Ready, s.Building, s.Review, s.Done, s.QAFailed}, s.Closed) {
			if n != "" && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		return filetracker.New(t.Dir, filetracker.Config{Prefix: t.Prefix, Statuses: names, Done: []string{s.Done}, AnyStatus: true, Closed: s.Closed}) //nolint:wrapcheck // its errors name the tracker
	case pack.KindCommand:
		return commandtracker.New(commandtracker.Config{Program: t.Program, Args: t.Args, Closed: p.Statuses.Closed}) //nolint:wrapcheck // as above
	case pack.KindGitHub:
		if t.Repo == "" {
			return nil, ErrNoGitHubRepo
		}
		cfg := githubConfig(p)
		cfg.Repo, cfg.Prefix = t.Repo, t.Prefix
		api, err := githubAPI(t.Repo)
		if err != nil {
			return nil, err
		}
		return githubtracker.New(api, cfg) //nolint:wrapcheck // its errors name the tracker
	}
	return nil, fmt.Errorf("no tracker of kind %q", t.Kind)
}

// ErrNoGitHubRepo is returned when afm has no pack and no repository to keep
// tickets in: with no pack, a run's tickets are its own repository's issues.
var ErrNoGitHubRepo = errors.New("the GitHub tracker names no repository: pass --github-repo owner/name, " +
	"keep a project with one (afm project add), or name it in a pack's [tracker] repo")

// githubAPI is GitHub's REST API for repo through the operator's gh. The
// client reuses no answer unasked, so a ticket read back after a write is
// read again.
func githubAPI(repo string) (githubtracker.API, error) {
	c, err := github.New(github.Config{Repo: repo})
	if err != nil {
		return nil, err //nolint:wrapcheck // it names the repository
	}
	return c, nil
}

// githubConfig is the GitHub tracker's workflow from the pack's statuses:
// ready, building, in review and QA failed are labels on an open issue,
// done closes it as completed and the closed ones as not planned.
func githubConfig(p pack.Pack) githubtracker.Config {
	s := p.Statuses
	var open []string
	for _, n := range []string{s.Ready, s.Building, s.Review, s.QAFailed} {
		if n != "" && n != s.Done && !slices.Contains(open, n) {
			open = append(open, n)
		}
	}
	return githubtracker.Config{Statuses: open, Done: s.Done, Closed: s.Closed}
}

// projectLister lists the server's kept projects.
type projectLister interface {
	ListProjects(ctx context.Context) ([]store.Project, error)
}

// openServerTracker is openSharedTracker for a server, whose default pack
// names no repository: its GitHub tracker sends each ticket to the kept
// project whose repository's tickets carry the ticket's key prefix.
func openServerTracker(p pack.Pack, getenv func(string) string, lim *linear.Limiter, projects projectLister) (orgTracker, error) {
	if p.Tracker.Kind != pack.KindGitHub || p.Tracker.Repo != "" {
		return openSharedTracker(p, getenv, lim)
	}
	return githubtracker.NewRouter(githubConfig(p), githubAPI, keptRepoOf(projects)), nil
}

// keptRepoOf finds the GitHub repository of the kept project whose
// tickets carry a key prefix: its --team, else its repository's name, as
// pack.ForRepo gives a run with no pack.
func keptRepoOf(projects projectLister) githubtracker.Resolver {
	return func(ctx context.Context, prefix string) (string, error) {
		ps, err := projects.ListProjects(ctx)
		if err != nil {
			return "", fmt.Errorf("list kept projects: %w", err)
		}
		for _, sp := range ps {
			ap, err := toProject(sp)
			if err != nil {
				continue
			}
			o := ap.Options
			if o.GitHubRepo != "" && pack.Default().ForRepo(o.GitHubRepo, o.Team).Tracker.Prefix == prefix {
				return o.GitHubRepo, nil
			}
		}
		return "", fmt.Errorf("no kept project's GitHub repository has tickets keyed %s-<number>; "+
			"keep one with afm project add --github-repo owner/name, or name the repo in a pack: %w", prefix, tracker.ErrNotFound)
	}
}

// checkPack asks tr what the pack relies on: that it answers a ListReady for
// the ready status, and that it knows every status name afm moves tickets
// to. It returns one error for each failure.
func checkPack(ctx context.Context, p pack.Pack, tr orgTracker) []error {
	var failures []error
	team, s := p.Tracker.Team, p.Statuses
	q := tracker.Query{Team: team, Project: p.Tracker.Project, State: s.Ready}
	if _, err := tr.ListReady(ctx, q); err != nil {
		failures = append(failures, fmt.Errorf("the tracker does not answer a ListReady of team %s's %q tickets: %w", team, s.Ready, err))
	}
	known, err := tr.Statuses(ctx, team)
	if err != nil {
		return append(failures, fmt.Errorf("list team %s's statuses: %w", team, err))
	}
	named := []struct{ what, name string }{{"ready", s.Ready}, {"building", s.Building}, {"in review", s.Review}, {"done", s.Done}}
	if s.QAFailed != "" {
		named = append(named, struct{ what, name string }{"QA failed", s.QAFailed})
	}
	for _, n := range named {
		if !slices.Contains(known, n.name) {
			failures = append(failures, fmt.Errorf("%s status %q is not one of team %s's statuses (%s)",
				n.what, n.name, team, strings.Join(known, ", ")))
		}
	}
	return failures
}

// loadPack loads the pack in dir and checks it, refusing a pack that fails
// with every failure named.
func loadPack(ctx context.Context, dir string, getenv func(string) string) (pack.Pack, error) {
	p, err := pack.Load(dir)
	if err != nil {
		return pack.Pack{}, err //nolint:wrapcheck // pack errors name the file
	}
	if err := verify(ctx, p, getenv); err != nil {
		return pack.Pack{}, fmt.Errorf("pack %s fails its checks: %w", p.Dir, err)
	}
	return p, nil
}

func verify(ctx context.Context, p pack.Pack, getenv func(string) string) error {
	skills := errors.Join(checkSkills(p, getenv)...)
	tr, err := openTracker(p, getenv)
	if err != nil {
		return errors.Join(err, skills)
	}
	return errors.Join(append(checkPack(ctx, p, tr), skills)...)
}

// checkSkills fails each [intake] skill the operator's Claude Code does not
// have, as it would only be found missing once intake ran.
func checkSkills(p pack.Pack, getenv func(string) string) []error {
	places := claudecli.SkillPlacesFor(getenv, p.PluginDirs)
	var failures []error
	for _, s := range []struct{ key, name string }{{"review", p.Intake.Review}, {"draft", p.Intake.Draft}} {
		if s.name != "" && !claudecli.SkillInstalled(places, s.name) {
			failures = append(failures, fmt.Errorf("[intake] %s skill %q is not installed in Claude Code (looked in %s and the pack's plugins)",
				s.key, s.name, places.ConfigDir))
		}
	}
	// The review gate must come with the pack, so every operator running
	// it reviews by the same skill.
	if line := p.Review.GateSkill; line != "" && !claudecli.PluginProvides(p.PluginDirs, pack.GateSkillName(line)) {
		failures = append(failures, fmt.Errorf("[review] gate_skill %q: no plugin in the pack's plugins/ provides %q",
			line, pack.GateSkillName(line)))
	}
	return failures
}

// sampleTitle is the sample ticket's title pack checks name, written as
// "type(scope): summary" so every template field shows.
const sampleTitle = "fix(api): Unlock keeps the badge"

// printNames shows the branch, pull request title and commit shape a sample
// ticket would get, so a person sees them before a run rather than in a
// failed check on the first pull request.
func printNames(w io.Writer, p pack.Pack) error {
	key := p.Tracker.Team + "-123"
	commit := cmp.Or(p.Git.CommitShape(), "not set")
	_, err := fmt.Fprintf(w, "A sample ticket %s %q would get:\n  branch:  %s\n  title:   %s\n  commit:  %s\n",
		key, sampleTitle, p.Git.BranchName(key, sampleTitle), p.Git.PRTitle(key, sampleTitle), commit)
	if err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

// PackCheck does `afm pack check` with the operator's environment.
func PackCheck(ctx context.Context, dir string, w io.Writer) error {
	room := stackRoom{}
	// Only a pack with recipes asks Docker or the store, so one without
	// checks on a machine with neither.
	if p, err := pack.Load(dir); err == nil && len(p.Stacks) > 0 {
		st := peakStore(ctx)
		if st != nil {
			defer func() { _ = st.Close() }()
		}
		room = storeRoom(st)
	}
	return packCheckRoom(ctx, dir, os.Getenv, sandbox.CLI(), room, w)
}

// peakStore opens the operator's store for the stack peaks runs and tries
// measured, or nil when there is none yet: a pack is often checked before
// afm has ever run.
func peakStore(ctx context.Context) *store.Store {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	path := withDefaults(cli.RunOptions{}, home).Store
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		return nil
	}
	return st
}

// packCheck checks a pack without asking whether its recipes fit in
// Docker's memory.
func packCheck(ctx context.Context, dir string, getenv func(string) string, d sandbox.Docker, w io.Writer) error {
	return packCheckRoom(ctx, dir, getenv, d, stackRoom{}, w)
}

// stepSays is a setup step in a sentence: its instructions, or, for a step
// with only a check, what afm setup would check.
func stepSays(s pack.Step) string {
	switch {
	case s.Instructions != "":
		return s.Instructions
	case s.Check != "":
		return "done when `" + s.Check + "` succeeds (afm setup checks it)"
	}
	return "afm setup checks it"
}

// packCheckRoom prints the pack's setup steps, since a failing check is
// often one of them not done yet, then checks the pack and its stack
// recipes, which d resolves. A recipe that needs more than Docker's whole
// memory, as room reads it, is warned of, not failed: the operator may
// raise the limit before the first run.
func packCheckRoom(ctx context.Context, dir string, getenv func(string) string, d sandbox.Docker, room stackRoom, w io.Writer) error {
	p, err := pack.Load(dir)
	if err != nil {
		return err //nolint:wrapcheck // pack errors name the file
	}
	if len(p.Setup) > 0 {
		if _, err := fmt.Fprintln(w, "Setup this pack needs first:"); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		for i, s := range p.Setup {
			if _, err := fmt.Fprintf(w, "  %d. %s: %s\n", i+1, s.Name, stepSays(s)); err != nil {
				return fmt.Errorf("write: %w", err)
			}
		}
	}
	if err := printNames(w, p); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "Builders may call: %s\n", strings.Join(slices.Concat(toolallow.BuilderAllowed, p.Build.BuilderTools), ", ")); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if err := errors.Join(verify(ctx, p, getenv), errors.Join(checkRecipes(ctx, p, d)...)); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Pack %s passed its checks: the %s tracker lists team %s's %q tickets and knows every status.\n",
		p.Dir, p.Tracker.Kind, p.Tracker.Team, p.Statuses.Ready)
	if err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return printRecipes(ctx, w, p.Stacks, room)
}

// printRecipes says each recipe passed, then warns of any that needs more
// than Docker's whole memory.
func printRecipes(ctx context.Context, w io.Writer, recipes []pack.Recipe, room stackRoom) error {
	var b strings.Builder
	for _, r := range recipes {
		fmt.Fprintf(&b, "Stack recipe [stacks.%s] for %s resolves, with no host network, privileged service or fixed host port.\n",
			r.Name, r.Repo)
	}
	for _, warning := range room.warnings(ctx, recipes, 0) {
		fmt.Fprintf(&b, "Warning: %s\n", warning)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

// checkRecipes checks each of the pack's stack recipes, as d resolves its
// Compose files, returning every failure with the recipe it is in.
func checkRecipes(ctx context.Context, p pack.Pack, d sandbox.Docker) []error {
	var failures []error
	for _, r := range p.Stacks {
		for _, err := range sandbox.CheckRecipe(ctx, d, r.Compose, r.SetupService) {
			failures = append(failures, fmt.Errorf("[stacks.%s]: %w", r.Name, err))
		}
	}
	return failures
}
