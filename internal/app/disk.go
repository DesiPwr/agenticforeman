package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// runDisk is the run's disk guard, with the pack's thresholds. It reads the
// host disk holding the repo's clone and, when any of the run's repos has a
// stack, Docker's, at the resource samples' interval. A check that waits
// for room is recorded as a capacity wait on its ticket, as a ticket whose
// stack waits is, so the inbox lists both alike.
func runDisk(o cli.RunOptions, p pack.Pack, st *store.Store, runID int64, lanes []cli.RunOptions, log *slog.Logger) *disk.Guard {
	r := disk.Reader{Path: o.Repo, Docker: hasStack(o, lanes), Log: log}
	return &disk.Guard{Read: r.Read, Limits: p.Disk.Limits(), Every: resources.DefaultInterval,
		Note: func(ctx context.Context, key, reason string) {
			kind, body := scheduler.EventCapacityCleared, map[string]string{}
			if reason != "" {
				kind, body = scheduler.EventCapacityWaiting, map[string]string{"check": capacity.CheckDisk, "reason": reason}
			}
			b, err := json.Marshal(body)
			if err == nil {
				_, err = st.AppendEvent(ctx, store.Event{RunID: runID, Kind: kind, Subject: key, Body: string(b)})
			}
			if err != nil && log != nil {
				log.Warn("record a check waiting for disk space", "ticket", key, "err", err)
			}
		}}
}

// diskUser is a run's part that takes the disk guard: its sandboxes, whose
// in-stack checks the guard holds and watches.
type diskUser interface{ SetDisk(g *disk.Guard) }

// useDisk has the run's capacity checks and every repo's sandboxes keep to
// g, so no stack or in-stack check starts while a disk is low.
func useDisk(deps scheduler.Deps, g *disk.Guard) {
	if gate, ok := deps.Capacity.(*capacity.Gate); ok {
		gate.Disk = g
	}
	for _, s := range allSandboxes(deps) {
		if u, ok := s.(diskUser); ok {
			u.SetDisk(g)
		}
	}
}

// allSandboxes are the sandboxes of every repo in the run, its own first.
func allSandboxes(deps scheduler.Deps) []scheduler.Sandboxes {
	all := []scheduler.Sandboxes{deps.Sandboxes}
	for _, name := range slices.Sorted(maps.Keys(deps.Lanes)) {
		all = append(all, deps.Lanes[name].Sandboxes)
	}
	return all
}
