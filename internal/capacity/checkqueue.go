package capacity

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/resources"
)

// The check queue. Every in-stack check, whoever asks for it,
// waits in the conductor's queue for the machine it runs on and starts only
// when what it was measured to use fits in that machine's room: its cores
// under the machine's cores less a margin, beside the checks running there,
// and its memory peak in Docker's free memory less theirs. Before the
// waiting, check_timeout and the agent's turn clock have not started: the
// check's own timeout begins when it runs.

// CheckRoom is the reason a ticket waits in the check queue, as its
// capacity_waiting event names the check.
const CheckRoom = "room"

// DefaultCoreMargin is the cores a machine keeps beside its admitted
// checks, for its builders, stacks and owner.
const DefaultCoreMargin = 1.0

// DefaultQueueEvery is how often a waiting check reads its machine's room
// again when nothing in the queue changed.
const DefaultQueueEvery = 5 * time.Second

// checkAgePriority is when waiting outweighs a ticket's normal priority,
// so a steady stream of higher-ranked checks cannot starve an older one.
const checkAgePriority = 10 * time.Minute

// DefaultRemoteHold is how long a worker's admitted check holds its room
// when the worker never says it ended, as when the worker went away.
const DefaultRemoteHold = 3 * time.Hour

// CheckUse is what an in-stack check was measured to use: cores on average
// and at peak, and its memory peak in bytes. The zero CheckUse is no
// measurement.
type CheckUse struct {
	CoresAvg   float64 `json:"cores_avg"`
	CoresPeak  float64 `json:"cores_peak"`
	MemoryPeak int64   `json:"memory_peak"`
}

// Measured says whether u holds a measurement.
func (u CheckUse) Measured() bool { return u.CoresAvg > 0 || u.CoresPeak > 0 || u.MemoryPeak > 0 }

// MachineRoom is what a machine has for checks: its cores and Docker's free
// memory in bytes, Unknown when Docker was not read.
type MachineRoom struct {
	Cores      int
	DockerFree int64
}

// Rank is a waiting check's normal place: a ticket with an open pull
// request goes first, then the run's build order, lowest first.
type Rank struct {
	OpenPR bool
	Order  int
}

func (r Rank) compare(o Rank) int {
	if r.OpenPR != o.OpenPR {
		if r.OpenPR {
			return -1
		}
		return 1
	}
	return cmp.Compare(r.Order, o.Order)
}

// compareWaiting is the priority shared by local and ledger queues. Once
// a check has waited long enough, the oldest goes first regardless of rank.
func compareWaiting(now time.Time, a Rank, since time.Time, b Rank, otherSince time.Time) int {
	aged := !since.IsZero() && now.Sub(since) >= checkAgePriority
	otherAged := !otherSince.IsZero() && now.Sub(otherSince) >= checkAgePriority
	switch {
	case aged && otherAged:
		return since.Compare(otherSince)
	case aged:
		return -1
	case otherAged:
		return 1
	default:
		return a.compare(b)
	}
}

// CheckAsk is one check asking to run: its machine, its ticket's run, repo
// and key, and the check's name. ID names the ask across a worker's polls;
// an empty one is given one by Admit.
type CheckAsk struct {
	ID      string `json:"id"`
	Machine string `json:"machine"`
	Run     int64  `json:"run"`
	Repo    string `json:"repo"`
	Key     string `json:"key"`
	Check   string `json:"check"`
}

// Release ends an admitted check, with what it measured, freeing its room.
type Release func(ctx context.Context, used CheckUse)

// CheckQueueConfig is the queue's: how it reads each machine's room, each
// check's measured use and each ticket's rank, how it records a new
// measurement and notes a ticket waiting ("" clears it), the conductor's
// own machine and the lock file it shares with other servers there (nil
// for none), the margins (zero is DefaultCoreMargin and
// DefaultDockerMargin), how often a waiting check looks again (zero is
// DefaultQueueEvery), and how long a worker's check holds its room at most
// (zero is DefaultRemoteHold).
type CheckQueueConfig struct {
	Room         func(ctx context.Context, machine string) (MachineRoom, error)
	Usage        func(ctx context.Context, repo, check string) (CheckUse, bool)
	Record       func(ctx context.Context, repo, check string, used CheckUse)
	Rank         func(ctx context.Context, a CheckAsk) Rank
	Note         func(ctx context.Context, a CheckAsk, reason string)
	Local        string
	Shared       *Ledger
	CoreMargin   float64
	MemoryMargin int64
	Every        time.Duration
	RemoteHold   time.Duration
	Now          func() time.Time
	Log          *slog.Logger
}

// CheckQueue is the conductor's queue of in-stack checks, one line a
// machine. It is safe for concurrent use.
type CheckQueue struct {
	cfg CheckQueueConfig

	mu      sync.Mutex
	seq     int
	waiting map[string]*queued
	running map[string]*queued
	wake    chan struct{} // closed and replaced when a check ends or leaves
}

// queued is a check in the queue: waiting, or admitted and running.
type queued struct {
	ask   CheckAsk
	use   CheckUse
	rank  Rank
	seq   int
	since time.Time // when it began waiting
	seen  time.Time // a worker's ask: its last poll, or when it started
	noted string
}

// NewCheckQueue is a queue with cfg.
func NewCheckQueue(cfg CheckQueueConfig) *CheckQueue {
	cfg.CoreMargin = cmp.Or(cfg.CoreMargin, DefaultCoreMargin)
	cfg.MemoryMargin = cmp.Or(cfg.MemoryMargin, DefaultDockerMargin)
	cfg.Every = cmp.Or(cfg.Every, DefaultQueueEvery)
	cfg.RemoteHold = cmp.Or(cfg.RemoteHold, DefaultRemoteHold)
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &CheckQueue{cfg: cfg, waiting: map[string]*queued{}, running: map[string]*queued{}, wake: make(chan struct{})}
}

// Admit waits until the check may run on its machine and returns what ends
// it. While it waits its ticket says so; it returns ctx's error when ctx
// ends first, leaving the queue.
func (q *CheckQueue) Admit(ctx context.Context, a CheckAsk) (Release, error) {
	if a.ID == "" {
		q.mu.Lock()
		q.seq++
		a.ID = "local-" + strconv.Itoa(q.seq)
		q.mu.Unlock()
	}
	for {
		q.mu.Lock()
		wake := q.wake
		q.mu.Unlock()
		ok, _ := q.Try(ctx, a)
		if ok {
			return func(ctx context.Context, used CheckUse) { q.Done(ctx, a.ID, used) }, nil
		}
		t := time.NewTimer(q.cfg.Every)
		select {
		case <-ctx.Done():
			t.Stop()
			q.Forget(context.WithoutCancel(ctx), a.ID)
			return nil, fmt.Errorf("wait for room on %s to run %s: %w", a.Machine, a.Check, ctx.Err())
		case <-wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// Try puts the ask in the queue when it is not there yet and admits it
// when it may run now, saying why not. A worker's ask is tried again on
// each poll under the same ID; one admitted already is admitted again.
func (q *CheckQueue) Try(ctx context.Context, a CheckAsk) (bool, string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.running[a.ID]; ok {
		return true, ""
	}
	q.expire()
	w := q.waiting[a.ID]
	if w == nil {
		w = q.enqueue(ctx, a)
	}
	w.seen = q.cfg.Now()
	why := q.admit(ctx, w)
	if why == "" {
		delete(q.waiting, a.ID)
		q.running[a.ID] = w
		if w.noted != "" {
			q.note(ctx, a, "")
		}
		return true, ""
	}
	why = fmt.Sprintf("waits for room on %s to run %s: %s", a.Machine, a.Check, why)
	if why != w.noted {
		w.noted = why
		q.note(ctx, a, why)
	}
	return false, why
}

// Done ends the admitted check id, recording what it measured.
func (q *CheckQueue) Done(ctx context.Context, id string, used CheckUse) {
	q.mu.Lock()
	r := q.running[id]
	delete(q.running, id)
	q.mu.Unlock()
	if r == nil {
		return
	}
	q.unshare(ctx, r)
	if used.Measured() && q.cfg.Record != nil {
		q.cfg.Record(ctx, r.ask.Repo, r.ask.Check, used)
	}
	q.mu.Lock()
	q.broadcast()
	q.mu.Unlock()
}

// Forget takes a waiting check out of the queue, its ticket's note cleared.
func (q *CheckQueue) Forget(ctx context.Context, id string) {
	q.mu.Lock()
	w := q.waiting[id]
	delete(q.waiting, id)
	q.broadcast()
	q.mu.Unlock()
	if w == nil {
		return
	}
	q.unshare(ctx, w)
	if w.noted != "" {
		q.note(ctx, w.ask, "")
	}
}

// unshare takes this queue's check w out of the lock file, waiting or
// admitted, so the other queues on the machine stop counting it.
func (q *CheckQueue) unshare(ctx context.Context, w *queued) {
	if q.cfg.Shared == nil || w.ask.Machine != q.cfg.Local {
		return
	}
	if err := q.cfg.Shared.Remove(ctx, w.ask.ID); err != nil {
		q.cfg.Log.Warn("take a check out of the lock file", "ticket", w.ask.Key, "check", w.ask.Check, "err", err)
	}
}

// broadcast wakes every waiting Admit; q.mu must be held.
func (q *CheckQueue) broadcast() {
	close(q.wake)
	q.wake = make(chan struct{})
}

func (q *CheckQueue) note(ctx context.Context, a CheckAsk, reason string) {
	if q.cfg.Note != nil {
		q.cfg.Note(context.WithoutCancel(ctx), a, reason)
	}
}

// enqueue adds a, with its measured use and its ticket's rank.
func (q *CheckQueue) enqueue(ctx context.Context, a CheckAsk) *queued {
	q.seq++
	w := &queued{ask: a, seq: q.seq, since: q.cfg.Now().UTC(), rank: Rank{Order: int(^uint(0) >> 1)}}
	if q.cfg.Usage != nil {
		w.use, _ = q.cfg.Usage(ctx, a.Repo, a.Check)
	}
	if q.cfg.Rank != nil {
		w.rank = q.cfg.Rank(ctx, a)
	}
	q.waiting[a.ID] = w
	return w
}

// expire drops a worker's asks it stopped polling for, and its admitted
// checks past the longest hold, as when the worker went away.
func (q *CheckQueue) expire() {
	now := q.cfg.Now()
	for id, w := range q.waiting {
		if w.ask.Machine != q.cfg.Local && now.Sub(w.seen) > 3*q.cfg.Every+time.Minute {
			delete(q.waiting, id)
		}
	}
	for id, r := range q.running {
		if r.ask.Machine != q.cfg.Local && now.Sub(r.seen) > q.cfg.RemoteHold {
			delete(q.running, id)
		}
	}
}

// admit says why w may not run now, "" when it may. Only the first waiting
// check of its machine may start, so the order holds.
func (q *CheckQueue) admit(ctx context.Context, w *queued) string {
	now := q.cfg.Now()
	if head := q.head(w.ask.Machine, now); head != w {
		return fmt.Sprintf("%s's %s goes first", head.ask.Key, head.ask.Check)
	}
	room, err := q.room(ctx, w.ask.Machine)
	if err != nil {
		return err.Error()
	}
	mine := q.runningOn(w.ask.Machine)
	if q.cfg.Shared == nil || w.ask.Machine != q.cfg.Local {
		return fits(w, mine, room, q.cfg.CoreMargin, q.cfg.MemoryMargin)
	}
	why, me := "", q.entry(w)
	err = q.cfg.Shared.Turn(ctx, me, func(running, waiting []LedgerEntry) bool {
		// Another queue's waiting check that goes first starts first, so
		// the order holds across every queue on the machine.
		for _, o := range waiting {
			if o.before(me, now) {
				why = fmt.Sprintf("%s's %s goes first", o.Key, o.Check)
				return false
			}
		}
		why = fits(w, slices.Concat(mine, fromLedger(running)), room, q.cfg.CoreMargin, q.cfg.MemoryMargin)
		return why == ""
	})
	if err != nil {
		return "could not read the other queues' checks: " + err.Error()
	}
	return why
}

// entry is w as the ledger keeps it.
func (q *CheckQueue) entry(w *queued) LedgerEntry {
	return LedgerEntry{Owner: q.cfg.Shared.Owner, PID: q.cfg.Shared.self(), ID: w.ask.ID, Key: w.ask.Key, Check: w.ask.Check, CoresAvg: w.use.CoresAvg,
		MemoryPeak: w.use.MemoryPeak, Measured: w.use.Measured(), OpenPR: w.rank.OpenPR, Order: w.rank.Order, Since: w.since}
}

func (q *CheckQueue) room(ctx context.Context, machine string) (MachineRoom, error) {
	if q.cfg.Room == nil {
		return MachineRoom{DockerFree: Unknown}, nil
	}
	r, err := q.cfg.Room(ctx, machine)
	if err != nil {
		return MachineRoom{}, fmt.Errorf("could not read the room on %s: %w", machine, err)
	}
	return r, nil
}

// head is the first waiting check on machine.
func (q *CheckQueue) head(machine string, now time.Time) *queued {
	var best *queued
	for _, w := range q.waiting {
		if w.ask.Machine != machine {
			continue
		}
		if best == nil || cmp.Or(compareWaiting(now, w.rank, w.since, best.rank, best.since), cmp.Compare(w.seq, best.seq)) < 0 {
			best = w
		}
	}
	return best
}

// runningOn are the checks running on machine, by when they were admitted.
func (q *CheckQueue) runningOn(machine string) []runningCheck {
	var out []runningCheck
	for _, r := range q.running {
		if r.ask.Machine == machine {
			out = append(out, runningCheck{key: r.ask.Key, check: r.ask.Check, use: r.use, seq: r.seq})
		}
	}
	slices.SortFunc(out, func(a, b runningCheck) int { return cmp.Compare(a.seq, b.seq) })
	return out
}

// runningCheck is a check that holds room on a machine, this server's or
// another's.
type runningCheck struct {
	key, check string
	use        CheckUse
	seq        int
}

func fromLedger(es []LedgerEntry) []runningCheck {
	out := make([]runningCheck, 0, len(es))
	for _, e := range es {
		use := CheckUse{CoresAvg: e.CoresAvg, MemoryPeak: e.MemoryPeak}
		if !e.Measured {
			use = CheckUse{}
		}
		out = append(out, runningCheck{key: e.Key, check: e.Check, use: use})
	}
	return out
}

// fits says why w does not fit beside running on a machine with room, ""
// when it does. A check never measured runs alone, and nothing starts
// beside one. A check alone that needs more cores than the machine keeps
// for checks runs anyway, as nothing afm runs would free more; Docker's
// memory it must fit, since stacks there may stop. Each running check
// holds its measured peak, as Docker's reading may not yet show it.
func fits(w *queued, running []runningCheck, room MachineRoom, coreMargin float64, memMargin int64) string {
	if !w.use.Measured() {
		if len(running) == 0 {
			return ""
		}
		return fmt.Sprintf("%s has not been measured, so it runs alone the first time, after the %d running there end", w.ask.Check, len(running))
	}
	var cores float64
	var mem int64
	for _, r := range running {
		if !r.use.Measured() {
			return fmt.Sprintf("%s's %s runs alone there the first time", r.key, r.check)
		}
		cores += r.use.CoresAvg
		mem += r.use.MemoryPeak
	}
	if budget := float64(room.Cores) - coreMargin; len(running) > 0 && room.Cores > 0 && cores+w.use.CoresAvg > budget {
		return fmt.Sprintf("it needs %.1f cores and the %d running checks use %.1f, over the %.1f of %d cores kept for checks",
			w.use.CoresAvg, len(running), cores, budget, room.Cores)
	}
	if room.DockerFree != Unknown {
		if after := room.DockerFree - mem - w.use.MemoryPeak; after < memMargin {
			return fmt.Sprintf("it needs %s of Docker's memory and %s is free, %s of it held by the running checks, with %s kept spare",
				resources.FormatBytes(w.use.MemoryPeak), resources.FormatBytes(max(room.DockerFree, 0)),
				resources.FormatBytes(mem), resources.FormatBytes(memMargin))
		}
	}
	return ""
}
