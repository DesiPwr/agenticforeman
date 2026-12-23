package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Projects returns every kept project by name.
func (b *backend) Projects(ctx context.Context) ([]api.Project, error) {
	ps, err := b.st.ListProjects(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	out := make([]api.Project, 0, len(ps))
	for _, p := range ps {
		ap, err := toProject(p)
		if err != nil {
			return nil, err
		}
		out = append(out, b.withBase(ctx, ap))
	}
	return out, nil
}

// CreateProject keeps a project the server has checked, once its pack
// passes its checks and its pools can be filled under that pack.
func (b *backend) CreateProject(ctx context.Context, p api.Project) (api.Project, error) {
	pk, err := b.packOf(ctx, p.Pack)
	if err != nil {
		return api.Project{}, &api.FieldError{Field: "pack", Reason: err.Error()}
	}
	if err := checkPools(p.Options, pk); err != nil {
		return api.Project{}, err
	}
	opts, err := json.Marshal(p.Options)
	if err != nil {
		return api.Project{}, fmt.Errorf("encode project %s: %w", p.Name, err)
	}
	sp, err := b.st.CreateProject(ctx, store.Project{Name: p.Name, Pack: p.Pack, Options: string(opts)})
	if errors.Is(err, store.ErrExists) {
		return api.Project{}, fmt.Errorf("%w: %w", api.ErrConflict, err)
	}
	if err != nil {
		return api.Project{}, err //nolint:wrapcheck // as above
	}
	return toProject(sp)
}

// Project returns one kept project.
func (b *backend) Project(ctx context.Context, name string) (api.Project, error) {
	p, err := b.st.GetProject(ctx, name)
	if err != nil {
		return api.Project{}, apiErr(err)
	}
	ap, err := toProject(p)
	if err != nil {
		return api.Project{}, err
	}
	return b.withBase(ctx, ap), nil
}

// withBase is p with its repo's default branch as its base when it has
// none: a project kept before a base was required. A run fills
// it the same way at its start, so a change to the project saves the
// branch its runs build on. One whose default cannot be told is left
// without, and refused as before until base= names one.
func (b *backend) withBase(ctx context.Context, p api.Project) api.Project {
	if strings.TrimSpace(p.Options.Base) != "" {
		return p
	}
	o := p.Options
	base, err := resolveBase(ctx, o.GitHubRepo, o.Repo, o.Remote, "")
	if err != nil {
		b.cfg.Log.Warn("project has no base and its repo's default branch cannot be told", "project", p.Name, "err", err)
		return p
	}
	p.Options.Base = base
	return p
}

// checkBase refuses a base the project's remote does not have, when the
// change names a new one; a base already kept is not read again.
func checkBase(ctx context.Context, was, next api.RunOptions) error {
	if next.Base == was.Base {
		return nil
	}
	if _, err := resolveBase(ctx, next.GitHubRepo, next.Repo, next.Remote, next.Base); err != nil {
		return &api.FieldError{Field: "base", Reason: err.Error()}
	}
	return nil
}

// SetProjectSettings keeps a project's new settings, once its pack can fill
// the pools they set, and records who changed what in the project's history
// and in each of its runs this server builds. Those runs take them at their
// next scaler tick. Settings worked out from a version of the project since
// changed are refused, so a change made at the same time is never undone.
func (b *backend) SetProjectSettings(ctx context.Context, name string, s api.Settings, by string, version int64) (api.Settings, error) {
	if err := s.Validate(); err != nil {
		return api.Settings{}, err //nolint:wrapcheck // a FieldError names the setting
	}
	p, err := b.Project(ctx, name)
	if err != nil {
		return api.Settings{}, err
	}
	if p.Version != version {
		return api.Settings{}, staleErr(name, version, p.Version)
	}
	pk, err := b.packOf(ctx, p.Pack)
	if err != nil {
		return api.Settings{}, err
	}
	o := p.Options.WithSettings(s)
	if err := checkPools(o, pk); err != nil {
		return api.Settings{}, err
	}
	changes := p.Options.Settings().Changes(s)
	if len(changes) == 0 {
		return s, nil
	}
	opts, err := json.Marshal(o)
	if err != nil {
		return api.Settings{}, fmt.Errorf("encode project %s: %w", name, err)
	}
	kept, err := json.Marshal(changes)
	if err != nil {
		return api.Settings{}, fmt.Errorf("encode settings change: %w", err)
	}
	_, err = b.st.UpdateProject(ctx, name, version, p.Pack, string(opts), by, string(kept))
	if errors.Is(err, store.ErrStale) {
		return api.Settings{}, fmt.Errorf("%w: %w", api.ErrConflict, err)
	}
	if err != nil {
		return api.Settings{}, apiErr(err)
	}
	body, err := json.Marshal(api.SettingsChanged{Project: name, By: by, Changes: changes})
	if err != nil {
		return api.Settings{}, fmt.Errorf("encode settings change: %w", err)
	}
	for _, id := range b.runsOf(name) {
		if err := b.event(ctx, id, api.EventSettingsChanged, name, string(body)); err != nil {
			return api.Settings{}, err
		}
	}
	b.cfg.Log.Info("project settings changed", "project", name, "by", by, "changes", string(body))
	return s, nil
}

// UpdateProject keeps a project's new repo, GitHub repo, pack, base branch
// and checks, once its pack passes its checks and can fill its pools, and
// records who changed what in its history. Runs already building keep what
// they started with.
func (b *backend) UpdateProject(ctx context.Context, name string, next api.Project, by string, version int64) (api.Project, error) {
	p, err := b.Project(ctx, name)
	if err != nil {
		return api.Project{}, err
	}
	if p.Version != version {
		return api.Project{}, staleErr(name, version, p.Version)
	}
	pk, err := b.packOf(ctx, next.Pack)
	if err != nil {
		return api.Project{}, &api.FieldError{Field: "pack", Reason: err.Error()}
	}
	if err := checkPools(next.Options, pk); err != nil {
		return api.Project{}, err
	}
	if err := checkBase(ctx, p.Options, next.Options); err != nil {
		return api.Project{}, err
	}
	changes := p.Changes(next)
	if len(changes) == 0 {
		return p, nil
	}
	opts, err := json.Marshal(next.Options)
	if err != nil {
		return api.Project{}, fmt.Errorf("encode project %s: %w", name, err)
	}
	kept, err := json.Marshal(changes)
	if err != nil {
		return api.Project{}, fmt.Errorf("encode project change: %w", err)
	}
	sp, err := b.st.UpdateProject(ctx, name, version, next.Pack, string(opts), by, string(kept))
	if errors.Is(err, store.ErrStale) {
		return api.Project{}, fmt.Errorf("%w: %w", api.ErrConflict, err)
	}
	if err != nil {
		return api.Project{}, apiErr(err)
	}
	b.cfg.Log.Info("project changed", "project", name, "by", by, "changes", string(kept))
	return toProject(sp)
}

// DeleteProject removes a kept project and its history, as by, unless one
// of this server's runs is building from it: that run reads it again, as
// when it continues, so it must finish or stop first.
func (b *backend) DeleteProject(ctx context.Context, name, by string) error {
	if ids := b.runsOf(name); len(ids) > 0 {
		return fmt.Errorf("project %s is building in run %d; stop it or let it finish before removing the project: %w", name, ids[0], api.ErrConflict)
	}
	if err := b.st.DeleteProject(ctx, name); err != nil {
		return apiErr(err)
	}
	b.cfg.Log.Info("project removed", "project", name, "by", by)
	return nil
}

func staleErr(name string, read, now int64) error {
	return fmt.Errorf("%w: project %s changed since it was read (version %d, now %d): read it again and resend",
		api.ErrConflict, name, read, now)
}

// ProjectHistory lists a project's kept settings changes, oldest first.
func (b *backend) ProjectHistory(ctx context.Context, name string) ([]api.ProjectChange, error) {
	cs, err := b.st.ListProjectChanges(ctx, name)
	if err != nil {
		return nil, apiErr(err)
	}
	out := make([]api.ProjectChange, 0, len(cs))
	for _, c := range cs {
		ac := api.ProjectChange{ID: c.ID, Project: c.Project, By: c.By, At: c.CreatedAt}
		if err := json.Unmarshal([]byte(c.Changes), &ac.Changes); err != nil {
			return nil, fmt.Errorf("read change %d of project %s: %w", c.ID, name, err)
		}
		out = append(out, ac)
	}
	return out, nil
}

// runsOf lists the runs this server builds for a project.
func (b *backend) runsOf(project string) []int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	var ids []int64
	for id, p := range b.projects {
		if p == project {
			ids = append(ids, id)
		}
	}
	return ids
}

// checkPools refuses settings whose pools the pack cannot fill, naming the
// setting to change.
func checkPools(o cli.RunOptions, p pack.Pack) error {
	err := runPools(o, p).Validate()
	var pe *scheduler.PoolError
	if !errors.As(err, &pe) {
		return err //nolint:wrapcheck // nil, or not a pool the settings name
	}
	field := map[string]string{scheduler.RoleBuilder: "builders", scheduler.RoleQA: "qa", scheduler.RoleReviewer: "reviewers"}[pe.Role]
	if field == "" {
		field = "max_agents"
	}
	return &api.FieldError{Field: field, Reason: pe.Reason}
}

func toProject(p store.Project) (api.Project, error) {
	var o api.RunOptions
	if err := json.Unmarshal([]byte(p.Options), &o); err != nil {
		return api.Project{}, fmt.Errorf("read project %s: %w", p.Name, err)
	}
	return api.Project{Name: p.Name, Pack: p.Pack, Options: o, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, UpdatedBy: p.UpdatedBy,
		Version: p.Version}, nil
}

// liveSettings are what reads a run's settings as it goes: the runner's
// turn cap, the review gate's rounds and check timeout, and the capacity
// gate's sandbox cap, usage limits, load cap, memory floor and CPU idle
// floor.
type liveSettings interface {
	SetTimeCap(d time.Duration) error
	SetLimits(rounds int, checkTimeout time.Duration)
	SetMaxSandbox(n int)
	SetUsageLimits(ctx context.Context, usageMax, weeklyCap float64) error
	SetMachineLimits(loadCap float64, memoryFloorMB int, cpuIdleFloor float64)
}

// capacitySettings are the settings that say how much a run builds at
// once, logged together when any changes.
type capacitySettings struct {
	builders, maxSandbox, maxAgents, memoryFloorMB int
	loadCap, cpuIdleFloor                          float64
}

func capacityOf(o cli.RunOptions) capacitySettings {
	return capacitySettings{builders: o.Builders, maxSandbox: o.MaxSandbox, maxAgents: o.MaxAgents, memoryFloorMB: o.MemoryFloorMB,
		loadCap: o.LoadCap, cpuIdleFloor: o.CPUIdleFloor}
}

// projectTuner reads the settings of the project a run started from at each
// scaler tick, hands those the scheduler does not apply itself to live, and
// returns the rest. The run keeps the settings it started with, flags given
// on top of the project included, except those changed since it started.
// A change to its capacity is logged once, with the new values.
func projectTuner(ctx context.Context, st *store.Store, started cli.RunOptions, p pack.Pack,
	live liveSettings, log *slog.Logger) (func(context.Context) (scheduler.Tuning, error), error) {
	settings := func(ctx context.Context) (api.Settings, error) {
		sp, err := st.GetProject(ctx, started.ProjectName)
		if err != nil {
			return api.Settings{}, err //nolint:wrapcheck // store errors say what failed
		}
		ap, err := toProject(sp)
		return ap.Options.Settings(), err
	}
	was, err := settings(ctx)
	if err != nil {
		return nil, err
	}
	logged := capacityOf(started)
	return func(ctx context.Context) (scheduler.Tuning, error) {
		now, err := settings(ctx)
		if err != nil {
			return scheduler.Tuning{}, err
		}
		o := started.WithSettings(started.Settings().Overlay(was, now))
		if err := live.SetTimeCap(o.TimeCap); err != nil {
			return scheduler.Tuning{}, err //nolint:wrapcheck // the runner's errors say what is wrong
		}
		live.SetLimits(o.ReviewRounds, o.CheckTimeout)
		live.SetMaxSandbox(o.MaxSandbox)
		// The plan usage limit is the server's one setting, read each tick
		// so a change holds without a restart.
		limit, err := st.UsageLimit(ctx)
		if err != nil {
			return scheduler.Tuning{}, err //nolint:wrapcheck // store errors say what failed
		}
		if err := live.SetUsageLimits(ctx, limit, o.WeeklyCap); err != nil {
			return scheduler.Tuning{}, err //nolint:wrapcheck // as above
		}
		floor, _ := capacity.IdleFloor(runtime.GOOS, o.CPUIdleFloor, o.CPUIdleFloorOff, o.LoadCap)
		live.SetMachineLimits(o.LoadCap, o.MemoryFloorMB, floor)
		if c := capacityOf(o); c != logged {
			logged = c
			log.Info("capacity settings changed", "project", started.ProjectName, "builders", c.builders, "max_sandbox", c.maxSandbox,
				"max_agents", c.maxAgents, "load_cap", c.loadCap, "memory_floor_mb", c.memoryFloorMB, "cpu_idle_floor", c.cpuIdleFloor)
		}
		return scheduler.Tuning{Pools: runPools(o, p), Poll: o.Poll}, nil
	}, nil
}
