package fleet

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// Where says which machine a ticket of a run builds on now, "" when none
// has it yet. The scheduler's record of each ticket's placement is one.
type Where func(ctx context.Context, run int64, ticket string) string

// API is the watch as the conductor's API serves it (api.WorkerPresence):
// a machine that may not check in is a conflict, and the presence list
// says where each ticket taken back builds now.
type API struct {
	W     *Watcher
	Where Where
}

var _ api.WorkerPresence = API{}

// conflict marks a refusal as the API's conflict.
func conflict(err error) error {
	if errors.Is(err, ErrRefused) || errors.Is(err, ErrNotHeld) {
		return fmt.Errorf("%w: %w", api.ErrConflict, err)
	}
	return err
}

// CheckIn is Watcher.CheckIn.
func (a API) CheckIn(ctx context.Context, hb workerproto.Heartbeat) (workerproto.CheckInAnswer, error) {
	ans, err := a.W.CheckIn(ctx, hb)
	return ans, conflict(err)
}

// Away is Watcher.Away.
func (a API) Away(ctx context.Context, g workerproto.GoingAway) error {
	return conflict(a.W.Away(ctx, g))
}

// SelfTest is Watcher.SelfTest.
func (a API) SelfTest(ctx context.Context, st workerproto.SelfTest) error {
	return conflict(a.W.SelfTest(ctx, st))
}

// Publish is Watcher.Publish.
func (a API) Publish(ctx context.Context, p workerproto.Publish) error {
	return conflict(a.W.Publish(ctx, p))
}

// Presence lists every machine that was approved, by name, with since when
// it is in its state, why, and the work taken back from it.
func (a API) Presence(ctx context.Context) ([]api.MachinePresence, error) {
	ms, err := a.W.cfg.Store.ListMachines(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the worker machines: %w", err)
	}
	out := []api.MachinePresence{}
	for _, m := range ms {
		if slices.Contains([]string{store.MachineAsked, store.MachineDeclined, store.MachineRemoved}, m.State) {
			continue
		}
		hist, err := a.W.cfg.Store.ListMachineHistory(ctx, m.ID)
		if err != nil {
			return nil, fmt.Errorf("read machine %s's history: %w", m.Name, err)
		}
		out = append(out, a.presence(ctx, m, hist))
	}
	return out, nil
}

// stateEntries are the history entries that begin each state.
var stateEntries = map[string][]string{
	store.MachineOnline:  {HistoryOnline, HistoryResumed},
	store.MachineOffline: {HistoryOffline},
	store.MachinePaused:  {HistoryHealthPause},
}

func (a API) presence(ctx context.Context, m store.Machine, hist []store.MachineHistory) api.MachinePresence {
	p := api.MachinePresence{Machine: m.Name, State: m.State, LastSeen: m.LastSeen, Work: []api.MovedWork{}}
	i := lastIndex(hist, stateEntries[m.State]...)
	if i < 0 {
		return p
	}
	p.Since, p.Why = hist[i].At, hist[i].Detail
	if n, ok := notice(m, hist); ok {
		p.Why = n.Why
	}
	if m.State == store.MachineOnline {
		return p
	}
	for _, h := range hist[i+1:] {
		if h.What != HistoryTookBack {
			continue
		}
		ticket, run := takenFrom(h.Detail)
		w := api.MovedWork{Ticket: ticket, Run: run}
		if a.Where != nil {
			w.To = a.Where(ctx, run, ticket)
		}
		p.Work = append(p.Work, w)
	}
	return p
}

// takenFrom is the ticket and run a taken-back entry names.
func takenFrom(detail string) (string, int64) {
	var ticket string
	var run int64
	_, _ = fmt.Sscanf(detail, "%s run %d", &ticket, &run)
	return ticket, run
}
