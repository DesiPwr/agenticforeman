package app

import (
	"context"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
)

// withCurrentSettings is o, about to continue run id, with every setting
// its project changed since the run took them in place of the run's own,
// as the live tuner applied them before the run stopped. The
// tuner of the continued run compares against the project as it is when
// the run continues, so a change made before a restart, which it would
// otherwise never see, is taken here; the project's settings now are kept
// as those the run took. Settings given with the run that the project has
// not changed are kept.
//
// A run an older afm kept without its project's settings takes the
// project's capacity settings as they are now, as it cannot tell those it
// was given from those it took; its other settings stay its own. A project
// that cannot be read leaves o as it was, and why is logged: the run still
// continues.
func (b *backend) withCurrentSettings(ctx context.Context, id int64, o cli.RunOptions) cli.RunOptions {
	if o.ProjectName == "" {
		return o
	}
	p, err := b.Project(ctx, o.ProjectName)
	if err != nil {
		b.cfg.Log.Error("read the run's project settings again; it continues with those it had", "run", id, "err", err)
		return o
	}
	now := p.Options.Settings()
	was := tookSettings(o, now)
	got := o.WithSettings(o.Settings().Overlay(was, now))
	// A project's usage_max of 0 is the default, which a run needs as a
	// number, as RunOptions.WithProject fills it at a start.
	if got.UsageMax == 0 {
		got.UsageMax = api.DefaultSettings().UsageMax
	}
	got.ProjectSettings = &now
	if changes := o.Settings().Changes(got.Settings()); len(changes) > 0 {
		b.cfg.Log.Info("a continued run takes its project's current settings", "run", id, "project", o.ProjectName, "changes", changes)
	}
	return got
}

// tookSettings are the project settings run o took when it started. A run
// kept without them is taken to have the project's settings now, except
// its capacity settings, which are its own, so every capacity setting
// that differs is taken from the project.
func tookSettings(o cli.RunOptions, now api.Settings) api.Settings {
	if o.ProjectSettings != nil {
		return *o.ProjectSettings
	}
	was := now
	was.MaxSandbox, was.MaxAgents, was.LoadCap, was.MemoryFloorMB, was.CPUIdleFloor = o.MaxSandbox, o.MaxAgents, o.LoadCap, o.MemoryFloorMB, o.CPUIdleFloor
	was.CPUIdleFloorOff = o.CPUIdleFloorOff
	return was
}
