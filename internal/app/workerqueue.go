package app

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/worker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// workerCheckQueue is the server's one queue for its worker machines'
// in-stack checks, made when first used. It spans every run: a
// worker's checks are admitted against the room it reports, whichever run
// each belongs to.
type workerCheckQueue struct {
	once sync.Once
	q    *capacity.CheckQueue
}

var _ api.WorkerCheckBackend = (*backend)(nil)

// checkQueue is the server's queue for its worker machines' checks.
func (b *backend) checkQueue() *capacity.CheckQueue {
	b.workerChecks.once.Do(func() {
		b.workerChecks.q = capacity.NewCheckQueue(capacity.CheckQueueConfig{
			Room: workerRoom(b.st), Usage: checkUsage(b.st), Record: recordCheckUsage(b.st, b.cfg.Log),
			Rank: checkRank(b.st), Note: noteRoomWait(b.st, b.cfg.Log), Log: b.cfg.Log,
			Ended: leaseOver(b.st),
		})
	})
	return b.workerChecks.q
}

// WorkerCheckAdmit answers a worker's in-stack check asking for room: the
// check is the ticket's under the machine's lease, and waits in the
// machine's line until its measured use fits.
func (b *backend) WorkerCheckAdmit(ctx context.Context, name string, a *workerproto.CheckAdmit) (*workerproto.CheckAdmitAnswer, error) {
	l, err := b.heldLease(ctx, name, a.Lease)
	if err != nil {
		return nil, err
	}
	ok, why := b.checkQueue().Try(ctx, capacity.CheckAsk{ID: name + "/" + a.ID, Machine: name, Run: l.RunID, Repo: a.Repo,
		Key: l.Ticket, Check: queuedName(a.Check), Stack: worker.LeaseTag(l.ID), Lease: l.ID})
	return &workerproto.CheckAdmitAnswer{Admitted: ok, Why: why}, nil
}

// leaseOver is whether the lease a worker's check was asked under is over.
// One that cannot be read is taken to hold still.
func leaseOver(st *store.Store) func(ctx context.Context, a capacity.CheckAsk) bool {
	return func(ctx context.Context, a capacity.CheckAsk) bool {
		l, err := st.GetMachineLease(ctx, a.Lease)
		if errors.Is(err, store.ErrNotFound) {
			return true
		}
		return err == nil && !l.RevokedAt.IsZero()
	}
}

// WorkerCheckDone frees an admitted check's room on its worker and keeps
// what it measured. A lease taken back since still frees it.
func (b *backend) WorkerCheckDone(ctx context.Context, name string, d *workerproto.CheckDone) error {
	b.checkQueue().Done(ctx, name+"/"+d.ID, capacity.CheckUse{CoresAvg: d.Cores, CoresPeak: d.CoresPeak, MemoryPeak: d.MemoryPeak})
	return nil
}

// heldLease is the live lease id that the machine name holds, a conflict
// when another machine holds it or it was taken back.
func (b *backend) heldLease(ctx context.Context, name, id string) (store.MachineLease, error) {
	m, err := b.st.MachineByName(ctx, name)
	if err != nil {
		return store.MachineLease{}, fmt.Errorf("machine %q: %w", name, api.ErrNotFound)
	}
	l, err := b.st.GetMachineLease(ctx, id)
	if err != nil || l.MachineID != m.ID || !l.RevokedAt.IsZero() {
		return store.MachineLease{}, fmt.Errorf("%w: %s holds no live lease %s", api.ErrConflict, name, id)
	}
	return l, nil
}

// workerRoom is a worker's room as it last reported it: its cores and
// Docker's free memory, unknown when it reported no Docker.
func workerRoom(st *store.Store) func(ctx context.Context, machine string) (capacity.MachineRoom, error) {
	return func(ctx context.Context, machine string) (capacity.MachineRoom, error) {
		m, err := st.MachineByName(ctx, machine)
		if err != nil {
			return capacity.MachineRoom{}, fmt.Errorf("read machine %s: %w", machine, err)
		}
		r, ok, err := latestReport(ctx, st, m)
		if err != nil {
			return capacity.MachineRoom{}, err
		}
		if !ok {
			return capacity.MachineRoom{}, fmt.Errorf("%s has not reported its resources yet", machine)
		}
		return roomOf(r), nil
	}
}

// roomPlacer chooses a worker by the room it reports for the ticket's
// stack: the cores it leaves idle, and Docker's free memory for
// the repo's measured stack peak.
func roomPlacer(st *store.Store, server string) fleet.Placer {
	return fleet.Placer{Store: st, Server: server,
		Room: func(ctx context.Context, m store.Machine) (fleet.Room, bool) {
			r, ok, err := latestReport(ctx, st, m)
			if err != nil || !ok {
				return fleet.Room{}, false
			}
			return placerRoomOf(r), true
		},
		StackNeed: func(ctx context.Context, repo string) int64 {
			n, err := st.StackPeak(ctx, repo)
			if err != nil {
				return 0
			}
			return n
		},
	}
}

// placerRoomOf is the room a worker's report gives placement: the cores it
// leaves idle, by its CPU idle when read and else its load, and Docker's
// free memory.
func placerRoomOf(r *workerproto.Resources) fleet.Room {
	cores := float64(r.CPUs) - r.Load
	if r.CPUIdle >= 0 {
		cores = float64(r.CPUs) * r.CPUIdle / 100
	}
	return fleet.Room{Cores: max(cores, 0), DockerFree: roomOf(r).DockerFree}
}

// roomOf is the room a worker's report gives. An older worker's names no
// running checks, so each is held at its whole peak.
func roomOf(r *workerproto.Resources) capacity.MachineRoom {
	room := capacity.MachineRoom{Cores: r.CPUs, DockerFree: capacity.Unknown}
	if r.DockerLimitMB > 0 {
		room.DockerFree = int64(max(r.DockerLimitMB-r.DockerUsedMB, 0)) << 20
		for _, c := range r.Checks {
			room.Checks = append(room.Checks, capacity.RunningMemory{Stack: c.Lease, Used: int64(c.MemoryMB) << 20})
		}
	}
	return room
}
