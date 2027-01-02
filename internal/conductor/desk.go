// Package conductor is the conductor's side of building tickets on worker
// machines. Workers pull: a machine asks for work, is handed a
// ticket under a lease, builds it with its own Claude login and GitHub
// access, and reports back. Everything that decides stays here: the lease,
// the record of every step, the review's placement and the pull request,
// which the conductor opens and owns. A machine whose lease was taken back
// is refused whatever it sends, so a ticket has one holder at a time.
package conductor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// The events of a worker build, on the ticket's subject in its run's log.
const (
	EventGranted = "worker_granted"
	// EventStarted is a worker starting the build of its grant.
	EventStarted      = "worker_started"
	EventPushed       = "worker_pushed"
	EventResult       = "worker_result"
	EventReviewPlaced = "worker_review_placed"
	EventRefused      = "worker_refused"
	EventPROpened     = "worker_pr_opened"
	// EventPRKept is a worker build of earlier work ending in the pull
	// request already open for it, which the conductor keeps.
	EventPRKept = "worker_pr_kept"
)

// ErrLeaseRevoked means a machine sent something under a lease it does not
// hold: taken back, another machine's, or for another ticket. It is a
// conflict, which the API answers 409.
var ErrLeaseRevoked = fmt.Errorf("%w: the machine does not hold the lease", api.ErrConflict)

// Eligibility says whether machine m may be given work of run r, and why
// not. Each rule that limits where work goes adds one.
type Eligibility func(ctx context.Context, m store.Machine, r Run) (ok bool, why string)

// RepoAllowed is an eligibility rule: the operator approved
// the machine for the run's repo. A machine approved for none gets none.
func RepoAllowed(_ context.Context, m store.Machine, r Run) (bool, string) {
	if slices.Contains(m.ReposAllowed, r.Repo) {
		return true, ""
	}
	return false, fmt.Sprintf("%s is not approved for %s", m.Name, r.Repo)
}

// PROpener opens pull requests in one repo. *github.Client is one.
type PROpener interface {
	Create(ctx context.Context, p github.NewPR) (github.PR, error)
}

// Config is the desk's: GitHub gives the pull request opener of a repo,
// Eligible are the checks every machine given work passes, Log is where
// it says what it did, and Now its clock (nil: time.Now). Poll is how
// often a build waiting on a machine looks again at its lease and the
// machine (zero: two seconds), so a take-back outside the desk, or the
// machine lost, ends it.
type Config struct {
	GitHub   func(repo string) (PROpener, error)
	Eligible []Eligibility
	Log      *slog.Logger
	Now      func() time.Time
	Poll     time.Duration
}

// Run is one run's part in worker builds: its id and repo, the remote the
// workers clone and push, its base, each ticket's branch and brief, its
// checks, the connectors its review needs and how its gate runs. Title,
// when set, is a pull request's title from the change its pushed branch
// makes, as the conductor titles its own; nil is "KEY: title".
// TitleFits says whether an open pull request's title may stay as it is;
// a kept one that does not is retitled, and nil keeps every title.
type Run struct {
	ID        int64
	Repo      string
	Remote    string
	Base      string
	Branch    func(tracker.Ticket) string
	Brief     func(tracker.Ticket) string
	Title     func(tracker.Ticket, naming.Change) (string, error)
	TitleFits func(t tracker.Ticket, title string) bool
	// Unchanged, when set, says whether head, pushed on branch, differs
	// from the base by no file, with its commit messages if so.
	Unchanged        func(ctx context.Context, branch, head string) ([]string, bool, error)
	Checks           []workerproto.CheckSpec
	ReviewConnectors []string
	Gate             workerproto.GateSpec
	// CommitShape is the repo's commit subject shape, for a work order's
	// brief; Stack its Compose stack, nil for none.
	CommitShape string
	Stack       *workerproto.StackSpec
	// CommitTemplate is the repo's commit subject template, which a worker
	// holds its builder's commits to before every push.
	CommitTemplate string
	// Hooks are what the run's agents' hooks and MCP servers need on a
	// worker, as on the conductor.
	Hooks workerproto.HookSpec
	// Builder is what the run adds to, and refuses, its builders and QA on
	// a worker, as on the conductor.
	Builder workerproto.BuilderSpec
	// Others are the run's other repos, by owner/name in lower case: a
	// ticket whose work order names one is granted, reviewed and published
	// with that repo's part, never this one's.
	Others map[string]Run
	// Unavailable, set on one of Others, is why a worker cannot be given
	// that repo's tickets, which the conductor then builds.
	Unavailable string
}

// Desk hands tickets to the machines that ask and keeps their record. One
// serves every run of a server.
type Desk struct {
	st  *store.Store
	cfg Config

	mu    sync.Mutex
	queue map[string][]*task                 // by machine: grants waiting for it to ask
	tasks map[string]*task                   // by lease: grants handed or waiting
	asked map[string]workerproto.WorkRequest // each machine's last work request
	// answered is each machine's last work request answered with a grant,
	// so the link's resend of it gets the same grant.
	answered map[string]answer
}

// task is one grant waiting for its machine's result. takenAt is when the
// machine took it, zero while it waits in the queue; started is set once
// the machine named it in a check-in, and requeued once it was put back
// in the queue. The three are read and written under the
// desk's lock.
type task struct {
	grant    workerproto.WorkGrant
	machine  string
	result   chan workerproto.Result
	ended    chan error
	takenAt  time.Time
	started  bool
	requeued bool
}

// New returns a desk on st.
func New(st *store.Store, cfg Config) *Desk {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Desk{st: st, cfg: cfg, queue: map[string][]*task{}, tasks: map[string]*task{}, asked: map[string]workerproto.WorkRequest{},
		answered: map[string]answer{}}
}

// RunWorkers builds one run's tickets on worker machines. It is the
// run's scheduler.Workers.
type RunWorkers struct {
	d   *Desk
	run Run
}

// ForRun is r's worker builds.
func (d *Desk) ForRun(r Run) *RunWorkers { return &RunWorkers{d: d, run: r} }

// of is the worker builds of the repo o's ticket is built in.
func (w *RunWorkers) of(o scheduler.WorkOrder) *RunWorkers {
	if o.Repo == "" || strings.EqualFold(o.Repo, w.run.Repo) {
		return w
	}
	r, ok := w.run.Others[strings.ToLower(o.Repo)]
	if !ok {
		r = Run{Repo: o.Repo, Unavailable: "the run has no worker settings for " + o.Repo}
	}
	r.ID = w.run.ID
	return &RunWorkers{d: w.d, run: r}
}

// Slots are the approved slots of each online machine eligible for the
// run, in any of its repos. Affordability and the run's own busy slots are the placement's to
// weigh (internal/scheduler v2).
func (w *RunWorkers) Slots(ctx context.Context) (map[string]int, error) {
	ms, err := w.d.st.ListMachines(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the worker machines: %w", err)
	}
	out := map[string]int{}
	for _, m := range ms {
		for _, r := range w.runs() {
			if ok, _ := w.d.eligible(ctx, m, r); ok {
				out[m.Name] = max(m.SlotsAllowed, 0)
				break
			}
		}
	}
	return out, nil
}

// runs are the run's part for each of its repos that workers can be given.
func (w *RunWorkers) runs() []Run {
	out := []Run{w.run}
	for _, r := range w.run.Others {
		if r.Unavailable == "" {
			r.ID = w.run.ID
			out = append(out, r)
		}
	}
	return out
}

// eligible is whether m is online and passes every eligibility for r.
func (d *Desk) eligible(ctx context.Context, m store.Machine, r Run) (bool, string) {
	if m.State != store.MachineOnline {
		return false, fmt.Sprintf("%s is %s, not online", m.Name, m.State)
	}
	for _, e := range d.cfg.Eligible {
		if ok, why := e(ctx, m, r); !ok {
			return false, why
		}
	}
	return true, ""
}

// Holds is the machine holding the ticket's live lease, if one does.
func (d *Desk) Holds(ctx context.Context, ticket string) (string, bool) {
	l, err := d.st.LiveMachineLease(ctx, ticket)
	if err != nil {
		return "", false
	}
	m, err := d.st.GetMachine(ctx, l.MachineID)
	if err != nil {
		return "", false
	}
	return m.Name, true
}

// Revoke takes a lease back, saying why, and ends the build waiting on it
// with ErrLeaseRevoked. Whatever the machine sends under it later is
// refused.
func (d *Desk) Revoke(ctx context.Context, lease, why string) error {
	if how, ok := d.startedWhy(lease); ok {
		why += "; " + how
	}
	d.cfg.Log.Warn("a lease is taken back", "lease", lease, "why", why)
	if err := d.st.RevokeMachineLease(ctx, lease, why); err != nil && !d.ended(ctx, lease) {
		return fmt.Errorf("take lease %s back: %w", lease, err)
	}
	d.mu.Lock()
	tk := d.tasks[lease]
	d.mu.Unlock()
	if tk != nil {
		select {
		case tk.ended <- fmt.Errorf("%w: lease %s was taken back: %s", ErrLeaseRevoked, lease, why):
		default:
		}
	}
	return nil
}

// ended is whether lease was already taken back in the record: the build
// waiting on it noticed its machine was lost, say, just before the watch
// took the machine's leases back. Taking it back again is done already.
func (d *Desk) ended(ctx context.Context, lease string) bool {
	l, err := d.st.GetMachineLease(ctx, lease)
	return err == nil && !l.RevokedAt.IsZero()
}

// handOver queues g for machine and waits for its result. A lease taken
// back ends it, through Revoke or straight in the store (pausing or
// removing a machine does that), and so does the machine leaving online
// or draining; so does ctx, taking the lease back. Ending drops a grant
// still queued, so the ticket comes back to the scheduler.
func (d *Desk) handOver(ctx context.Context, machine string, g workerproto.WorkGrant) (workerproto.Result, error) {
	tk := &task{grant: g, machine: machine, result: make(chan workerproto.Result, 1), ended: make(chan error, 1)}
	// Logged before the grant is queued, so the hand-off always precedes
	// the worker taking it in serve.log, however soon the worker asks.
	d.cfg.Log.Info("a ticket is handed to a worker", "ticket", g.Ticket.Key, "machine", machine, "lease", g.Lease, "task", g.Task)
	d.mu.Lock()
	d.queue[machine] = append(d.queue[machine], tk)
	d.tasks[g.Lease] = tk
	d.mu.Unlock()
	defer d.forget(tk)
	// A take-back between granting the lease and registering tk found no
	// task to tell, so the lease is looked at once before waiting.
	if err := d.stillHeld(ctx, g.Lease); err != nil {
		return workerproto.Result{}, err
	}
	tick := time.NewTicker(cmp.Or(d.cfg.Poll, 2*time.Second))
	defer tick.Stop()
	for {
		select {
		case r := <-tk.result:
			return r, nil
		case err := <-tk.ended:
			return workerproto.Result{}, err
		case <-tick.C:
			if err := d.stillHeld(ctx, g.Lease); err != nil {
				return workerproto.Result{}, err
			}
		case <-ctx.Done():
			if err := d.Revoke(context.WithoutCancel(ctx), g.Lease, "the run stopped"); err != nil {
				d.cfg.Log.Warn("take back a lease as the run stopped", "lease", g.Lease, "err", err)
			}
			return workerproto.Result{}, fmt.Errorf("wait for %s on %s: %w", g.Ticket.Key, machine, ctx.Err())
		}
	}
}

// stillHeld is nil while lease is live and its machine online or
// draining. A lease taken back outside the desk is ErrLeaseRevoked; a
// machine in any other state has the lease taken back, saying so. A
// failed read keeps waiting: the next look may do better.
func (d *Desk) stillHeld(ctx context.Context, lease string) error {
	l, err := d.st.GetMachineLease(ctx, lease)
	if err != nil {
		d.cfg.Log.Warn("look at a waiting build's lease", "lease", lease, "err", err)
		return nil
	}
	if !l.RevokedAt.IsZero() {
		return errNotHeld("lease %s was taken back: %s", lease, l.RevokedWhy)
	}
	m, err := d.st.GetMachine(ctx, l.MachineID)
	if err != nil {
		d.cfg.Log.Warn("look at a waiting build's machine", "lease", lease, "err", err)
		return nil
	}
	if m.State == store.MachineOnline || m.State == store.MachineDraining {
		return nil
	}
	why := fmt.Sprintf("%s is %s", m.Name, m.State)
	if how, ok := d.startedWhy(lease); ok {
		why += "; " + how
	}
	if err := d.st.RevokeMachineLease(context.WithoutCancel(ctx), lease, why); err != nil {
		d.cfg.Log.Warn("take back a lost machine's lease", "lease", lease, "err", err)
	}
	return errNotHeld("lease %s was taken back: %s", lease, why)
}

// forget drops tk from the queue and the tasks.
func (d *Desk) forget(tk *task) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.tasks, tk.grant.Lease)
	d.forgetAnswer(tk.grant.Lease)
	d.queue[tk.machine] = slices.DeleteFunc(d.queue[tk.machine], func(o *task) bool { return o == tk })
}

// task is the grant waiting on lease, nil when none does.
func (d *Desk) task(lease string) *task {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.tasks[lease]
}

// errNotHeld wraps ErrLeaseRevoked saying why.
func errNotHeld(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrLeaseRevoked, fmt.Sprintf(format, args...))
}

// isNotFound is whether err is a store miss.
func isNotFound(err error) bool { return errors.Is(err, store.ErrNotFound) }
