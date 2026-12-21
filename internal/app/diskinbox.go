package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// diskItems are the run's free disk space against its limits, when its
// latest sample is under them or a ticket waits for space, then each
// ticket whose stack or check waits for disk space. Plenty of space needs
// no person, so it is left to afm top and the resources view. A
// run with no sample, or one taken with no disk reading, shows no space.
func (b *backend) diskItems(ctx context.Context, r store.Run) ([]api.InboxItem, error) {
	var out []api.InboxItem
	space, read, err := b.lastDisk(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	waiting, err := b.waitingForDisk(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	if read {
		limits := b.diskLimits(ctx, r)
		if limits.Low(space) != "" || len(waiting) > 0 {
			out = append(out, api.InboxItem{Kind: api.InboxDisk, Subject: "disk", RunID: r.ID, Text: limits.Against(space)})
		}
	}
	for _, key := range slices.Sorted(maps.Keys(waiting)) {
		why := waiting[key]
		out = append(out, api.InboxItem{Kind: api.InboxLowDisk, Subject: key, RunID: r.ID, Ticket: key, Reason: why, Text: "waits: " + why})
	}
	return out, nil
}

// lastDisk is the disk reading of the run's latest resource sample, and
// whether it has one: no sample yet, or one with no disk reading, is not a
// failure.
func (b *backend) lastDisk(ctx context.Context, runID int64) (disk.Space, bool, error) {
	e, err := b.st.LastSubjectEvent(ctx, runID, "run", resources.EventSampled)
	if errors.Is(err, store.ErrNotFound) {
		return disk.Space{}, false, nil
	}
	if err != nil {
		return disk.Space{}, false, err //nolint:wrapcheck // store errors say what failed
	}
	var s resources.Sample
	if err := json.Unmarshal([]byte(e.Body), &s); err != nil {
		return disk.Space{}, false, fmt.Errorf("read resource sample %d: %w", e.ID, err)
	}
	if s.Machine.Disk == nil {
		return disk.Space{}, false, nil
	}
	return *s.Machine.Disk, true, nil
}

// diskLimits are the limits run r's disk guard, and so its capacity gate,
// keeps to: its pack's [disk], else afm's defaults. A pack that no longer
// loads costs the item only the pack's own limits.
func (b *backend) diskLimits(ctx context.Context, r store.Run) disk.Limits {
	p, err := b.runPack(ctx, r)
	if err != nil {
		b.cfg.Log.Warn("read the pack of a run for its disk limits", "run", r.ID, "err", err)
		return disk.Limits{}.WithDefaults()
	}
	return p.Disk.Limits()
}

// waitingForDisk is each ticket whose latest capacity event says it waits
// for disk space, with why.
func (b *backend) waitingForDisk(ctx context.Context, runID int64) (map[string]string, error) {
	evs, err := b.st.ListKindEvents(ctx, runID, scheduler.CapacityEventKinds...)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	out := map[string]string{}
	for _, e := range evs {
		delete(out, e.Subject)
		var body struct {
			Check  string `json:"check"`
			Reason string `json:"reason"`
		}
		if e.Kind == scheduler.EventCapacityWaiting && json.Unmarshal([]byte(e.Body), &body) == nil && body.Check == capacity.CheckDisk {
			out[e.Subject] = body.Reason
		}
	}
	return out, nil
}
