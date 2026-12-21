package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// epicPlans are the epics whose build plan this server is making, and why
// each epic's last plan or start failed.
type epicPlans struct {
	mu       sync.Mutex
	planning map[string]bool
	failed   map[string]string
	at       map[string]time.Time // when each epic's plan began, or last ended
	moves    int                  // counts each begin and end, for Home's pulse
}

func newEpicPlans() *epicPlans {
	return &epicPlans{planning: map[string]bool{}, failed: map[string]string{}, at: map[string]time.Time{}}
}

func (p *epicPlans) begin(epic string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.planning[epic] = true
	delete(p.failed, epic)
	p.at[epic] = time.Now()
	p.moves++
}

// end records a plan made, or why it failed.
func (p *epicPlans) end(epic string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.planning, epic)
	if err != nil {
		p.failed[epic] = err.Error()
	}
	p.at[epic] = time.Now()
	p.moves++
}

func (p *epicPlans) state(epic string) (planning bool, failed string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.planning[epic], p.failed[epic]
}

// since is when epic's plan began being made, or, made or failed, ended;
// zero when this server made none.
func (p *epicPlans) since(epic string) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.at[epic]
}

// pulse moves each time a plan begins or ends.
func (p *epicPlans) pulse() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.moves
}

// BuildEpic plans the epic's created tickets that no run holds as one run
// across their repos, from the epic's kept project and options, or, the
// first time, from those sent, which are then kept. The plan is made in
// the background and waits for a person; approving it starts the run.
func (b *backend) BuildEpic(ctx context.Context, epic string, o api.EpicBuildOptions) (api.Epic, error) {
	// One build at a time, so two clicks cannot plan the tickets twice.
	b.buildMu.Lock()
	defer b.buildMu.Unlock()
	f, err := b.st.FollowByEpic(ctx, epic)
	if err != nil {
		return api.Epic{}, apiErr(err)
	}
	e, err := b.epicView(ctx, f, false, time.Now().Add(b.statuses.wait))
	if err != nil {
		return api.Epic{}, err
	}
	if err := cannotBuild(e); err != nil {
		return api.Epic{}, err
	}
	opts, kept, err := b.epicBuildOptions(ctx, f.Epic, o)
	if err != nil {
		return api.Epic{}, err
	}
	ro, err := b.epicRunOptions(ctx, f.Epic, opts, e.ToBuild)
	if err != nil {
		return api.Epic{}, err
	}
	if !kept {
		if err := b.st.SetEpicBuild(ctx, store.EpicBuild{Epic: f.Epic, Project: opts.Project, Repos: storeRepos(opts.Repos),
			Builders: opts.Builders, UsageMax: opts.UsageMax, WeeklyCap: opts.WeeklyCap, By: o.By}); err != nil {
			return api.Epic{}, err //nolint:wrapcheck // the store says what it was doing
		}
	}
	b.planEpic(ctx, f.Epic, ro, o.By)
	b.cfg.Log.Info("planning an epic's build", "epic", f.Epic, "tickets", e.ToBuild, "project", ro.ProjectName, "by", o.By)
	return b.Epic(ctx, epic)
}

// keptBuildOptions are an epic's kept build options as the API sends them.
func keptBuildOptions(k store.EpicBuild) api.EpicBuildOptions {
	o := api.EpicBuildOptions{Project: k.Project, Builders: k.Builders, UsageMax: k.UsageMax, WeeklyCap: k.WeeklyCap, By: k.By}
	for _, r := range k.Repos {
		o.Repos = append(o.Repos, api.EpicRepo{Repo: r.Repo, Project: r.Project})
	}
	return o
}

func storeRepos(repos []api.EpicRepo) []store.EpicBuildRepo {
	var out []store.EpicBuildRepo
	for _, r := range repos {
		out = append(out, store.EpicBuildRepo{Repo: r.Repo, Project: r.Project})
	}
	return out
}

// cannotBuild says why an epic may not start a build now, wrapping
// ErrConflict; nil when it may.
func cannotBuild(e api.Epic) error {
	switch {
	case e.CanBuild:
		return nil
	case e.Planning:
		return fmt.Errorf("%w: epic %s's build is being planned", api.ErrConflict, e.Epic)
	case buildLive(e):
		return fmt.Errorf("%w: run %d of epic %s is %s", api.ErrConflict, e.BuildRun, e.Epic, e.BuildRunState)
	case len(e.ToBuild) == 0:
		return fmt.Errorf("%w: epic %s has no created ticket left to build", api.ErrConflict, e.Epic)
	}
	return fmt.Errorf("%w: epic %s has drafts not yet created", api.ErrConflict, e.Epic)
}

// epicBuildOptions are the epic's kept build options, saying they were
// kept, or else o with its defaults, checked.
func (b *backend) epicBuildOptions(ctx context.Context, epic string, o api.EpicBuildOptions) (api.EpicBuildOptions, bool, error) {
	k, err := b.st.EpicBuild(ctx, epic)
	if err == nil {
		return keptBuildOptions(k), true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return api.EpicBuildOptions{}, false, err //nolint:wrapcheck // the store says what it was doing
	}
	o = o.WithDefaults()
	return o, false, o.Check()
}

// epicRunOptions are the options of a run of an epic's tickets: the
// project's, with the epic as the tracker project, the tickets picked, the
// builders and usage limits set over the project's, and each repo's stack
// recipe from the pack. A ticket drafted for a repo the project lacks is
// refused, as are options no run could start with.
func (b *backend) epicRunOptions(ctx context.Context, epic string, opts api.EpicBuildOptions, tickets []string) (cli.RunOptions, error) {
	if len(opts.Repos) > 0 {
		return b.eachRepoRunOptions(ctx, epic, opts, tickets)
	}
	p, err := b.Project(ctx, opts.Project)
	if err != nil {
		return cli.RunOptions{}, fmt.Errorf("%w: the epic's project: %w", api.ErrInvalid, err)
	}
	o := api.RunOptions{ProjectName: p.Name, Project: epic, Tickets: tickets,
		Builders: opts.Builders, UsageMax: opts.UsageMax, WeeklyCap: opts.WeeklyCap}
	o = o.WithProject(p, map[string]bool{"ProjectName": true, "Project": true, "Tickets": true,
		"Builders": true, "UsageMax": true, "WeeklyCap": true})
	// Each of the project's other repos takes its options from it, as the
	// plan and the epic's page say.
	o.OtherRepos = slices.Clone(o.OtherRepos)
	for i := range o.OtherRepos {
		o.OtherRepos[i].Project = p.Name
	}
	return b.checkedRun(ctx, o)
}

// checkedRun is o with its repo's stack recipe and its pack's status
// names, as StartRun gives them, refused when no run could start with it.
func (b *backend) checkedRun(ctx context.Context, o cli.RunOptions) (cli.RunOptions, error) {
	o, err := b.WithRecipe(ctx, o)
	if err != nil {
		return cli.RunOptions{}, err
	}
	pk, err := b.packOf(ctx, o.Pack)
	if err != nil {
		return cli.RunOptions{}, err
	}
	// As StartRun does, so they are checked as the run will have them.
	if s := pk.Statuses; pk.Loaded() {
		o.ReadyState, o.InProgressState, o.ReviewState, o.DoneState = s.Ready, s.Building, s.Review, s.Done
	}
	if err := b.checkTicketRepos(ctx, o); err != nil {
		return cli.RunOptions{}, err
	}
	if err := o.Validate(); err != nil {
		return cli.RunOptions{}, err //nolint:wrapcheck // it names the option
	}
	return o, checkPools(o, pk)
}

// planEpic makes the plan of a run of an epic's tickets in the background,
// as afm plan does: the architect's work takes minutes.
func (b *backend) planEpic(ctx context.Context, epic string, o cli.RunOptions, by string) {
	po := runPlanOptions(o, by)
	po.ProjectName, po.Pack, po.Model, po.TimeCap, po.UsageMax = o.ProjectName, o.Pack, o.Model, o.TimeCap, o.UsageMax
	b.epicPlans.begin(epic)
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		_, err := b.Plan(context.WithoutCancel(ctx), po)
		b.epicPlans.end(epic, err)
		if err != nil {
			b.cfg.Log.Error("plan an epic's build", "epic", epic, "err", err)
		}
	}()
}

// startEpicRun starts the run of a plan an epic's build made, once a
// person approves it, with the epic's kept options. A run of another
// repo's project, or of every ready ticket, is left to afm run. A start
// that failed is shown on the epic's page and returned.
func (b *backend) startEpicRun(ctx context.Context, r store.Run) error {
	k, err := b.st.EpicBuild(ctx, r.Epic)
	if errors.Is(err, store.ErrNotFound) {
		return nil // not an epic built from its page
	}
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	saved, err := b.st.GetPlan(ctx, r.ID)
	if err != nil {
		b.epicPlans.end(r.Epic, err)
		return err //nolint:wrapcheck // store errors say what failed
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return fmt.Errorf("read run %d's plan: %w", r.ID, err)
	}
	if len(p.Picked) == 0 {
		return nil
	}
	o, err := b.epicRunOptions(ctx, r.Epic, keptBuildOptions(k), p.Picked)
	if err == nil && !strings.EqualFold(o.GitHubRepo, r.Repo) {
		return nil
	}
	if err == nil {
		_, err = b.StartRun(ctx, o)
	}
	if err != nil {
		err = fmt.Errorf("start run %d: %w", r.ID, err)
		b.epicPlans.end(r.Epic, err)
		b.cfg.Log.Error("start an epic's approved run", "epic", r.Epic, "run", r.ID, "err", err)
	}
	return err
}

// buildState is where building an epic stands: its runs, the created
// tickets none holds and not done, and whether a build may start, which
// needs every draft created.
func (b *backend) buildState(ctx context.Context, epic string, keys []string, pendingDrafts int, done map[string]bool) (api.EpicBuildState, error) {
	var s api.EpicBuildState
	s.Planning, s.BuildError = b.epicPlans.state(epic)
	runs, err := b.st.EpicRuns(ctx, epic)
	if err != nil {
		return s, err //nolint:wrapcheck // the store says what it was doing
	}
	var shown store.Run
	for _, r := range runs {
		if shown.ID == 0 || runLive(r) && !runLive(shown) {
			shown = r
		}
	}
	held, err := b.heldKeys(ctx, runs, &s)
	if err != nil {
		return s, err
	}
	s.BuildRun, s.BuildRunState = shown.ID, shown.State
	if err := b.shownPlan(ctx, shown, &s); err != nil {
		return s, err
	}
	for _, k := range keys {
		if !done[k] && !held[k] {
			s.ToBuild = append(s.ToBuild, k)
		}
	}
	s.CanBuild = pendingDrafts == 0 && !s.Planning && !runLive(shown) && len(s.ToBuild) > 0
	k, err := b.st.EpicBuild(ctx, epic)
	switch {
	case err == nil:
		kept := keptBuildOptions(k)
		s.BuildOptions = &kept
	case !errors.Is(err, store.ErrNotFound):
		return s, err //nolint:wrapcheck // as above
	}
	return s, nil
}

// heldKeys are the tickets the runs hold. A stopped run that cannot be
// continued holds none, as nothing can take them up again; it is added to
// s's freed runs, with why its tickets are offered again.
func (b *backend) heldKeys(ctx context.Context, runs []store.Run, s *api.EpicBuildState) (map[string]bool, error) {
	held := map[string]bool{}
	for _, r := range runs {
		stuck, err := cannotContinue(ctx, b.st, r)
		if err != nil {
			return nil, err
		}
		if stuck {
			s.FreedRuns = append(s.FreedRuns, r.ID)
			continue
		}
		if err := b.runKeys(ctx, r, held); err != nil {
			return nil, err
		}
	}
	s.OfferedAgain = offeredAgain(s.FreedRuns)
	return held, nil
}

// cannotContinue says whether r is stopped and cannot be continued: an
// older afm started it without keeping its options, so afm run
// --continue refuses it and only a new run can build its tickets.
func cannotContinue(ctx context.Context, st *store.Store, r store.Run) (bool, error) {
	if r.State != store.RunStopped {
		return false, nil
	}
	_, err := st.RunStart(ctx, r.ID)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	return false, err //nolint:wrapcheck // the store says what it was doing
}

// notContinuedWhy is why a stopped run cannot be continued.
const notContinuedWhy = "an older afm started it without keeping its options"

// offeredAgain says why the tickets of the freed runs are offered to build
// again; empty when there are none.
func offeredAgain(freed []int64) string {
	if len(freed) == 0 {
		return ""
	}
	ids := make([]string, len(freed))
	for i, id := range freed {
		ids[i] = fmt.Sprint(id)
	}
	return fmt.Sprintf("%s %s %s stopped and cannot be continued (%s), so %s tickets not done are offered to build again",
		plural(len(freed), "run", "runs"), strings.Join(ids, ", "), plural(len(freed), "is", "are"), notContinuedWhy,
		plural(len(freed), "its", "their"))
}

// shownPlan sets where the plan of the epic's shown run stands, and, when
// it failed, why, unless this server knows a later failure.
func (b *backend) shownPlan(ctx context.Context, shown store.Run, s *api.EpicBuildState) error {
	if shown.ID == 0 {
		return nil
	}
	var err error
	if s.PlanState, err = b.runPlanState(ctx, shown); err != nil || s.PlanState != api.PlanFailed || s.BuildError != "" {
		return err
	}
	s.BuildError, err = b.planFailure(ctx, shown.ID)
	return err
}

// runKeys adds to held the tickets run r holds: those it built or builds,
// and, while its plan waits or builds, the plan's picked ones. A plan
// rejected or closed before building holds none, so they may be planned
// again.
func (b *backend) runKeys(ctx context.Context, r store.Run, held map[string]bool) error {
	ts, err := b.st.ListTickets(ctx, r.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	for _, t := range ts {
		held[t.Key] = true
	}
	if !runLive(r) {
		return nil
	}
	saved, err := b.st.GetPlan(ctx, r.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return fmt.Errorf("read run %d's plan: %w", r.ID, err)
	}
	for _, k := range p.Picked {
		held[k] = true
	}
	return nil
}

// buildLive says whether an epic's build is under way: its plan is being
// made, or a run of it is planned or building.
func buildLive(e api.Epic) bool {
	return e.Planning || e.BuildRunState == store.RunPlanned || e.BuildRunState == store.RunRunning
}
