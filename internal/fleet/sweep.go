package fleet

import (
	"context"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Sweep marks offline every online or draining machine silent for longer
// than the timeout, taking its work back.
func (w *Watcher) Sweep(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	ms, err := w.cfg.Store.ListMachines(ctx)
	if err != nil {
		return fmt.Errorf("read the worker machines: %w", err)
	}
	now := w.cfg.Now()
	for _, m := range ms {
		if m.State != store.MachineOnline && m.State != store.MachineDraining {
			continue
		}
		silent := now.Sub(m.LastSeen)
		if m.LastSeen.IsZero() || silent <= w.cfg.Timeout {
			continue
		}
		why := fmt.Sprintf("no check-in for %s, past the %s timeout", silent.Round(time.Second), w.cfg.Timeout)
		if err := w.offline(ctx, m, why); err != nil {
			return err
		}
	}
	return nil
}

// Run sweeps every so often until ctx ends: a tenth of the timeout, so a
// machine is marked offline soon after the timeout passes.
func (w *Watcher) Run(ctx context.Context) {
	t := time.NewTicker(max(w.cfg.Timeout/10, 100*time.Millisecond))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := w.Sweep(ctx); err != nil && ctx.Err() == nil {
			w.cfg.Log.Warn("sweep the worker machines", "err", err)
		}
	}
}

// offline marks m offline, once, and takes back every lease it holds.
func (w *Watcher) offline(ctx context.Context, m store.Machine, why string) error {
	ok, err := w.cfg.Store.SwapMachineState(ctx, m.ID, []string{store.MachineOnline, store.MachineDraining, store.MachineApproved}, store.MachineOffline)
	if err != nil {
		return fmt.Errorf("mark machine %s offline: %w", m.Name, err)
	}
	if !ok {
		return nil
	}
	w.cfg.Log.Warn("a worker is offline; its work is taken back", "machine", m.Name, "why", why)
	if err := w.note(ctx, m, HistoryOffline, why); err != nil {
		return err
	}
	return w.takeBack(ctx, m, m.Name+" is offline: "+why)
}

// takeBack takes back every lease m holds, saying why, each in its
// history. One that cannot be taken back does not stop the rest.
func (w *Watcher) takeBack(ctx context.Context, m store.Machine, why string) error {
	ls, err := w.cfg.Store.LiveMachineLeases(ctx, m.ID)
	if err != nil {
		return fmt.Errorf("read machine %s's leases: %w", m.Name, err)
	}
	var failed error
	for _, l := range ls {
		if err := w.cfg.Reclaim.Revoke(ctx, l.ID, why); err != nil {
			w.cfg.Log.Error("take a lease back", "machine", m.Name, "lease", l.ID, "ticket", l.Ticket, "err", err)
			failed = fmt.Errorf("take back %s from %s: %w", l.Ticket, m.Name, err)
			continue
		}
		if err := w.note(ctx, m, HistoryTookBack, takenDetail(l)); err != nil {
			return err
		}
	}
	return failed
}

// takenDetail is a taken-back entry's detail: the ticket, its run and the
// lease, read back by Notices.
func takenDetail(l store.MachineLease) string {
	return fmt.Sprintf("%s run %d lease %s", l.Ticket, l.RunID, l.ID)
}

// takenTicket is the ticket a taken-back entry names.
func takenTicket(detail string) string {
	var ticket string
	_, _ = fmt.Sscanf(detail, "%s", &ticket)
	return ticket
}
