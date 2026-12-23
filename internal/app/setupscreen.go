package app

import (
	"cmp"
	"context"
	"fmt"
	"runtime"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Switches are every switch for what afm does without asking,
// each as the operator set it, else at its default.
func (b *backend) Switches(ctx context.Context) ([]api.Switch, error) {
	kept, err := b.st.Switches(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	out := make([]api.Switch, 0, len(api.SwitchDefs))
	for _, d := range api.SwitchDefs {
		i := slices.IndexFunc(kept, func(s store.Switch) bool { return s.Name == d.Name })
		if i < 0 {
			out = append(out, d.Switch(false, false, "", nil))
			continue
		}
		at := kept[i].At
		out = append(out, d.Switch(kept[i].On, true, kept[i].By, &at))
	}
	return out, nil
}

// SetSwitch keeps one switch as by set it. It takes effect on the next
// read of it: the feed's next read, a run's next CI poll, the next sweep.
func (b *backend) SetSwitch(ctx context.Context, name string, on bool, by string) (api.Switch, error) {
	d, err := api.SwitchDefOf(name)
	if err != nil {
		return api.Switch{}, err //nolint:wrapcheck // it names the switch
	}
	if err := b.st.SetSwitch(ctx, store.Switch{Name: name, On: on, By: by}); err != nil {
		return api.Switch{}, err //nolint:wrapcheck // as above
	}
	b.cfg.Log.Info("switch set", "switch", name, "on", on, "by", by)
	now := b.now()
	return d.Switch(on, true, by, &now), nil
}

// switchOn reads one switch: as kept, else its default. A store that
// cannot be read gives the default, which is afm's behaviour before the
// switch existed.
func switchOn(ctx context.Context, st *store.Store, name string) bool {
	d, err := api.SwitchDefOf(name)
	if err != nil {
		return false
	}
	kept, err := st.Switches(ctx)
	if err != nil {
		return d.Default
	}
	for _, s := range kept {
		if s.Name == name {
			return s.On
		}
	}
	return d.Default
}

// Capacity is the machine as read now, what a new agent must stay within,
// and each kept project's builder limits. The API server adds the servers.
func (b *backend) Capacity(ctx context.Context) (api.Capacity, error) {
	ps, err := b.Projects(ctx)
	if err != nil {
		return api.Capacity{}, err
	}
	out := api.Capacity{Machine: b.machineRoom(ctx), Projects: make([]api.ProjectLimits, 0, len(ps))}
	for _, p := range ps {
		o := p.Options
		floor, byDefault := capacity.IdleFloor(runtime.GOOS, o.CPUIdleFloor, o.CPUIdleFloorOff, o.LoadCap)
		out.Projects = append(out.Projects, api.ProjectLimits{Name: p.Name, Builders: cmp.Or(o.Builders, 4), QA: cmp.Or(o.QA, 2),
			Reviewers: cmp.Or(o.Reviewers, 1), MaxAgents: cmp.Or(o.MaxAgents, 6), CPUIdleFloor: floor, CPUIdleFloorDefault: byDefault})
	}
	return out, nil
}

// machineRoom reads the machine and checks it for one more agent, with
// afm's default limits, as a run with none of its own does.
func (b *backend) machineRoom(ctx context.Context) api.MachineRoom {
	cpus := runtime.NumCPU()
	l := capacity.Limits{}.WithDefaults(cpus)
	var byDefault bool
	l.CPUIdleFloor, byDefault = capacity.IdleFloor(runtime.GOOS, 0, false, 0)
	out := api.MachineRoom{CPUs: cpus, LoadCap: l.LoadCap, MemoryFloorMB: l.MemoryFloor >> 20,
		CPUIdle: capacity.Unknown, CPUIdleFloor: l.CPUIdleFloor, CPUIdleFloorDefault: byDefault}
	var reader capacity.MachineReader = capacity.System{CPU: &b.cpu}
	if b.cfg.Machine != nil {
		reader = b.cfg.Machine
	}
	m, err := reader.Read(ctx)
	if err != nil {
		out.Why = fmt.Sprintf("afm cannot read this machine: %v", err)
		return out
	}
	out.FreeMemoryMB, out.Load, out.CPUIdle = m.FreeMemory>>20, m.Load, m.CPUIdle
	v := l.Check(capacity.Reading{FreeMemory: m.FreeMemory, Load: m.Load, CPUIdle: m.CPUIdle, OwnCPU: m.OwnCPU}, 0, 0)
	out.Room, out.Why = v.OK(), v.Reason
	return out
}
