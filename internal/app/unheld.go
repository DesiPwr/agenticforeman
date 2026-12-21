package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// holdingStates are the states in which a run still holds a ticket: all
// but those out of it (dropped, moved, done or closed).
var holdingStates = []string{scheduler.StateQueued, scheduler.StateBuilding, scheduler.StateReview, scheduler.StateStalled,
	scheduler.StateHeld, scheduler.StateInterrupted, scheduler.StateResumed}

// withUnheldInProgress is set with each picked ticket it left out only for
// being in the tracker's in-progress state planned after all, when no
// running run holds it: dropped tickets were left in progress, and afm
// plan refused them until a person moved them back.
func withUnheldInProgress(ctx context.Context, st *store.Store, o cli.PlanOptions, tr readyLister, set tracker.ReadySet) (tracker.ReadySet, error) {
	if len(o.Tickets) == 0 || o.InProgressState == "" || o.InProgressState == o.ReadyState {
		return set, nil
	}
	var free []string
	for _, h := range set.LeftOut {
		if h.Status != o.InProgressState {
			continue
		}
		held, err := heldByLiveRun(ctx, st, h.Key)
		if err != nil {
			return set, err
		}
		if !held {
			free = append(free, h.Key)
		}
	}
	if len(free) == 0 {
		return set, nil
	}
	more, err := tr.ListReady(ctx, tracker.Query{Team: o.Team, Project: o.Project, State: o.InProgressState, Keys: free})
	if err != nil {
		return set, fmt.Errorf("list the tickets in progress that no run holds: %w", err)
	}
	set.LeftOut = slices.DeleteFunc(slices.Clone(set.LeftOut), func(h tracker.Held) bool { return slices.Contains(free, h.Key) })
	set.Ready = append(set.Ready, more.Ready...)
	set.Blocked = append(set.Blocked, more.Blocked...)
	set.Held = append(set.Held, more.Held...)
	set.LeftOut = append(set.LeftOut, more.LeftOut...)
	for k, v := range more.Linked {
		if set.Linked == nil {
			set.Linked = map[string][]string{}
		}
		set.Linked[k] = v
	}
	return set, nil
}

// heldByLiveRun reports whether a running run still holds key.
func heldByLiveRun(ctx context.Context, st *store.Store, key string) (bool, error) {
	ts, err := st.TicketInRuns(ctx, key, holdingStates...)
	if err != nil {
		return false, err //nolint:wrapcheck // the store says what it was reading
	}
	for _, t := range ts {
		r, err := st.GetRun(ctx, t.RunID)
		if err != nil {
			return false, err //nolint:wrapcheck // as above
		}
		if r.State == store.RunRunning {
			return true, nil
		}
	}
	return false, nil
}

// trackerMover moves tickets between tracker states. *linear.Client is one.
type trackerMover interface {
	MoveTo(ctx context.Context, key, state string) error
}

// toRunReady are the keys of set's tickets planned that are not in the
// state the plan's run lists them in, so it would never build them: those
// planned from the in-progress state, or from a --ready-state other than
// the pack's.
func toRunReady(o cli.PlanOptions, set tracker.ReadySet, tickets []plan.Ticket) []string {
	state := cmp.Or(o.RunReadyState, o.ReadyState)
	status := map[string]string{}
	for _, t := range set.Ready {
		status[t.Key] = t.Status
	}
	for _, b := range set.Blocked {
		status[b.Key] = b.Status
	}
	var out []string
	for _, t := range tickets {
		if s := status[t.Key]; s != "" && s != state {
			out = append(out, t.Key)
		}
	}
	return out
}

// moveToRunReady moves keys to the state the plan's run lists, when tr
// can move tickets.
func moveToRunReady(ctx context.Context, o cli.PlanOptions, tr readyLister, keys []string) error {
	m, ok := tr.(trackerMover)
	if !ok || len(keys) == 0 {
		return nil
	}
	state := cmp.Or(o.RunReadyState, o.ReadyState)
	for _, k := range keys {
		if err := m.MoveTo(ctx, k, state); err != nil {
			return fmt.Errorf("move %s to %s, where its run lists it: %w", k, state, err)
		}
	}
	return nil
}
