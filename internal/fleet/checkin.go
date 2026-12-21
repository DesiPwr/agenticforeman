package fleet

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// CheckIn keeps a worker's heartbeat: the machine is seen now, an approved
// or offline one is online again, and the answer names each lease it holds
// that it must drop, as it was taken back or was never its own, and says
// when it is paused and should test itself.
func (w *Watcher) CheckIn(ctx context.Context, hb workerproto.Heartbeat) (workerproto.CheckInAnswer, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	m, err := w.machine(ctx, hb.Machine)
	if err != nil {
		return workerproto.CheckInAnswer{}, err
	}
	if err := w.cfg.Store.SeeMachine(ctx, m.ID, w.cfg.Now()); err != nil {
		return workerproto.CheckInAnswer{}, fmt.Errorf("check in machine %s: %w", m.Name, err)
	}
	if err := w.online(ctx, m); err != nil {
		return workerproto.CheckInAnswer{}, err
	}
	ans := workerproto.CheckInAnswer{Machine: m.Name, Drop: []workerproto.LeaseRevoked{}}
	for _, id := range hb.Leases {
		drop, err := w.drop(ctx, m, id)
		if err != nil {
			return workerproto.CheckInAnswer{}, err
		}
		if drop != nil {
			ans.Drop = append(ans.Drop, *drop)
			continue
		}
		if a, ok := w.cfg.Reclaim.(acknowledger); ok {
			a.Acknowledge(id)
		}
	}
	if err := w.takeBackUnreported(ctx, m, hb.Leases); err != nil {
		return workerproto.CheckInAnswer{}, err
	}
	if m.State == store.MachinePaused {
		if err := w.answerPaused(ctx, m, &ans); err != nil {
			return workerproto.CheckInAnswer{}, err
		}
	}
	return ans, nil
}

// takenAt says when a lease's worker took its grant, false while the
// grant still waits for it to ask. The conductor's desk is one.
type takenAt interface {
	TakenAt(lease string) (time.Time, bool)
}

// acknowledger hears each lease a worker names in a check-in, so it knows
// the worker has the grant. The conductor's desk is one.
type acknowledger interface {
	Acknowledge(lease string)
}

// requeuer puts a grant its worker never acknowledged back in its queue,
// false when it must be taken back instead. The conductor's desk is one.
type requeuer interface {
	Requeue(machine, lease string) bool
}

// takeBackUnreported takes back each live lease of m its check-in does not
// name, once the grace has passed since the worker took the grant: a
// worker killed and restarted inside the timeout, or one whose grant or
// result was lost in a short drop, holds no build for it, and without
// this the build waiting on it would wait forever while the worker keeps
// checking in. A grant still waiting at the desk, or taken within the
// grace and so perhaps not yet in a check-in, is kept.
func (w *Watcher) takeBackUnreported(ctx context.Context, m store.Machine, reported []string) error {
	ls, err := w.cfg.Store.LiveMachineLeases(ctx, m.ID)
	if err != nil {
		return fmt.Errorf("read machine %s's leases: %w", m.Name, err)
	}
	for _, l := range ls {
		if slices.Contains(reported, l.ID) {
			continue
		}
		held, past := w.pastGrace(l)
		if !past {
			continue
		}
		if q, ok := w.cfg.Reclaim.(requeuer); ok && q.Requeue(m.Name, l.ID) {
			// Its grant was most likely lost on the way: the
			// worker gets it on its next ask, and nothing failed.
			w.cfg.Log.Warn("a worker never acknowledged its grant; it goes back in the queue", "machine", m.Name, "lease", l.ID, "ticket", l.Ticket)
			continue
		}
		why := fmt.Sprintf("%s checks in without it, %s after it took the grant", m.Name, held.Round(time.Second))
		w.cfg.Log.Warn("a worker no longer holds a lease; it is taken back", "machine", m.Name, "lease", l.ID, "ticket", l.Ticket)
		if err := w.cfg.Reclaim.Revoke(ctx, l.ID, why); err != nil {
			return fmt.Errorf("take back %s from %s: %w", l.Ticket, m.Name, err)
		}
		if err := w.note(ctx, m, HistoryTookBack, takenDetail(l)); err != nil {
			return err
		}
	}
	return nil
}

// pastGrace is how long l's worker has had its grant, and whether that is
// past the grace: timed from when the worker took it at the desk, or from
// the grant when the desk does not know it. A grant still waiting at the
// desk is never past.
func (w *Watcher) pastGrace(l store.MachineLease) (time.Duration, bool) {
	since := l.GrantedAt
	if d, ok := w.cfg.Reclaim.(takenAt); ok {
		at, handed := d.TakenAt(l.ID)
		if !handed {
			return 0, false
		}
		if !at.IsZero() {
			since = at
		}
	}
	held := w.cfg.Now().Sub(since)
	return held, held > w.cfg.Grace
}

// online brings an approved or offline machine online, saying so in its
// history. A paused or draining machine stays as it is.
func (w *Watcher) online(ctx context.Context, m store.Machine) error {
	if m.State != store.MachineApproved && m.State != store.MachineOffline {
		return nil
	}
	ok, err := w.cfg.Store.SwapMachineState(ctx, m.ID, []string{m.State}, store.MachineOnline)
	if err != nil || !ok {
		return err //nolint:wrapcheck // the store names the machine
	}
	detail := "checked in"
	if m.State == store.MachineOffline {
		detail = "checked in again after being offline; it takes new work"
	}
	w.cfg.Log.Info("a worker is online", "machine", m.Name)
	return w.note(ctx, m, HistoryOnline, detail)
}

// drop is the lease revoked message for a lease m must drop, nil for one
// it still holds.
func (w *Watcher) drop(ctx context.Context, m store.Machine, id string) (*workerproto.LeaseRevoked, error) {
	l, err := w.cfg.Store.GetMachineLease(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return &workerproto.LeaseRevoked{Lease: id, Why: "the conductor holds no such lease"}, nil
	case err != nil:
		return nil, fmt.Errorf("read lease %s of machine %s: %w", id, m.Name, err)
	case !l.RevokedAt.IsZero():
		return &workerproto.LeaseRevoked{Lease: id, Ticket: l.Ticket, Why: "the lease was taken back: " + l.RevokedWhy}, nil
	case l.MachineID != m.ID:
		return &workerproto.LeaseRevoked{Lease: id, Ticket: l.Ticket, Why: w.holder(ctx, l) + " holds the lease, not " + m.Name}, nil
	}
	return nil, nil
}

// holder names the machine holding l.
func (w *Watcher) holder(ctx context.Context, l store.MachineLease) string {
	ms, err := w.cfg.Store.ListMachines(ctx)
	if err == nil {
		if i := slices.IndexFunc(ms, func(m store.Machine) bool { return m.ID == l.MachineID }); i >= 0 {
			return ms[i].Name
		}
	}
	return fmt.Sprintf("machine %d", l.MachineID)
}

// Publish allows a machine to push a ticket's branch or open its pull
// request only while it holds the ticket's live lease. A lease taken back,
// held by another machine or unknown is refused, so a worker that returns
// after its ticket moved publishes nothing for it, whether or not it has
// checked in since: the conductor's record decides, not what the worker
// last heard.
func (w *Watcher) Publish(ctx context.Context, p workerproto.Publish) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	m, err := w.machine(ctx, p.Machine)
	if err != nil {
		return err
	}
	drop, err := w.drop(ctx, m, p.Lease)
	if err != nil {
		return err
	}
	if drop != nil {
		w.cfg.Log.Warn("refused a worker's push or pull request for a lease it does not hold",
			"machine", m.Name, "lease", p.Lease, "ticket", drop.Ticket, "what", p.What, "why", drop.Why)
		return fmt.Errorf("%w: %s may not %s for lease %s: %s", ErrNotHeld, m.Name, publishing(p.What), p.Lease, drop.Why)
	}
	return nil
}

// ErrNotHeld is a machine asking to publish for a lease it does not hold.
var ErrNotHeld = errors.New("the machine does not hold the lease")

// publishing is what a publish asks to do, as a refusal says it.
func publishing(what string) string {
	if what == workerproto.PublishPullRequest {
		return "open a pull request"
	}
	return "update the ticket's branch"
}

// Away takes a worker's work back at once when it says it is about to
// sleep, have its lid closed or stop, rather than after the timeout.
func (w *Watcher) Away(ctx context.Context, g workerproto.GoingAway) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	m, err := w.machine(ctx, g.Machine)
	if err != nil {
		return err
	}
	why := "it said it is going away"
	if g.Why != "" {
		why = "it said it is going away: " + g.Why
	}
	return w.offline(ctx, m, why)
}
