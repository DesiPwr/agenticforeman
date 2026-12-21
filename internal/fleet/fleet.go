// Package fleet is the conductor's watch over its worker machines
// : each worker checks in every few seconds; one silent past the
// timeout, or one that said it is going away, is marked offline and its
// tickets are taken back so they build elsewhere from the last pushed
// work; a worker that returns is told to drop what was taken back; and a
// worker whose builds fail where the same tickets pass elsewhere is paused
// until a self-test on it passes. The operator hears of each once.
//
// The machine's state is store.Machine.State, which this package
// sets between online, offline and paused; what happened and when is kept
// in the machine's history.
package fleet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// DefaultTimeout is how long a worker may go without checking in before
// it is marked offline.
const DefaultTimeout = 2 * time.Minute

// DefaultCheckIn is how often a worker checks in: often enough that a
// drop of a few seconds never nears the timeout.
const DefaultCheckIn = 5 * time.Second

// DefaultGrace is how long after a worker took a grant the conductor waits
// for its check-ins to name the lease before taking it back: three
// check-ins, so a check-in sent while the grant was on its way, or one
// lost, does not take back a build that has just begun.
const DefaultGrace = 3 * DefaultCheckIn

// What a machine's history says of its presence.
const (
	HistoryOnline   = "online"
	HistoryOffline  = "offline"
	HistoryTookBack = "work taken back"
)

// ErrRefused is a machine that may not check in: asked, declined or
// removed.
var ErrRefused = errors.New("the machine may not check in")

// Store is what the watch reads and writes of the conductor's record.
// *store.Store is one.
type Store interface {
	ListMachines(ctx context.Context) ([]store.Machine, error)
	MachineByName(ctx context.Context, name string) (store.Machine, error)
	SwapMachineState(ctx context.Context, id int64, from []string, to string) (bool, error)
	SeeMachine(ctx context.Context, id int64, at time.Time) error
	AddMachineHistory(ctx context.Context, h store.MachineHistory) (store.MachineHistory, error)
	ListMachineHistory(ctx context.Context, machine int64) ([]store.MachineHistory, error)
	GetMachineLease(ctx context.Context, id string) (store.MachineLease, error)
	LiveMachineLeases(ctx context.Context, machine int64) ([]store.MachineLease, error)
	RevokeMachineLease(ctx context.Context, id, why string) error
}

// Reclaimer takes a lease back from its machine, saying why, and ends the
// build waiting on it so the ticket builds elsewhere. The conductor's desk
// of worker builds is one.
type Reclaimer interface {
	Revoke(ctx context.Context, lease, why string) error
}

// Config is the watch's: its record, what takes leases back (nil takes
// them back in the record alone), the timeout (zero is DefaultTimeout),
// how long a lease its worker does not report is kept (zero is
// DefaultGrace), how many tickets must fail on a machine and pass
// elsewhere before it is paused (zero is DefaultFailures), its clock (nil
// is time.Now) and log.
type Config struct {
	Store    Store
	Reclaim  Reclaimer
	Timeout  time.Duration
	Grace    time.Duration
	Failures int
	Now      func() time.Time
	Log      *slog.Logger
}

// Watcher watches the conductor's worker machines. One serves a server.
type Watcher struct {
	cfg Config
	// mu keeps a check-in and a sweep from deciding on the same machine at
	// once, so a sweep that read an old check-in time cannot mark offline
	// a machine that has just checked in.
	mu sync.Mutex
}

// New is a watcher with cfg.
func New(cfg Config) *Watcher {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.Grace <= 0 {
		cfg.Grace = DefaultGrace
	}
	if cfg.Failures <= 0 {
		cfg.Failures = DefaultFailures
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.Reclaim == nil && cfg.Store != nil {
		cfg.Reclaim = recordOnly{cfg.Store}
	}
	return &Watcher{cfg: cfg}
}

// recordOnly takes a lease back in the record alone, for a conductor with
// no desk of worker builds to end.
type recordOnly struct{ st Store }

func (r recordOnly) Revoke(ctx context.Context, lease, why string) error {
	return r.st.RevokeMachineLease(ctx, lease, why) //nolint:wrapcheck // the store names the lease
}

// Timeout is how long a worker may be silent.
func (w *Watcher) Timeout() time.Duration { return w.cfg.Timeout }

// mayCheckIn are the states a machine checks in from.
var mayCheckIn = []string{store.MachineApproved, store.MachineOnline, store.MachineOffline, store.MachinePaused, store.MachineDraining}

// machine is the machine named name, refused unless it may check in.
func (w *Watcher) machine(ctx context.Context, name string) (store.Machine, error) {
	m, err := w.cfg.Store.MachineByName(ctx, name)
	if err != nil {
		return store.Machine{}, fmt.Errorf("check in machine %s: %w", name, err)
	}
	for _, s := range mayCheckIn {
		if m.State == s {
			return m, nil
		}
	}
	return store.Machine{}, fmt.Errorf("%w: %s is %s", ErrRefused, name, m.State)
}

// note keeps one history entry by the conductor.
func (w *Watcher) note(ctx context.Context, m store.Machine, what, detail string) error {
	if _, err := w.cfg.Store.AddMachineHistory(ctx, store.MachineHistory{MachineID: m.ID, By: "conductor", What: what, Detail: detail}); err != nil {
		return fmt.Errorf("record %q on machine %s: %w", what, m.Name, err)
	}
	return nil
}
