package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	// The desk's event kinds; this package's tests name a fake conductor.
	cdesk "github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// ErrHeld marks a build that stopped for a person's decision no builder
// can make: its result is OutcomeHeld, so the conductor holds the ticket
// rather than build it again.
var ErrHeld = errors.New("held for a person")

// WorkDesk is a worker's way to its conductor's desk of builds. *Client is
// one.
type WorkDesk interface {
	Work(ctx context.Context, req workerproto.WorkRequest) (*workerproto.WorkGrant, error)
	Event(ctx context.Context, e workerproto.EventReport) error
	Finish(ctx context.Context, r workerproto.Result) error
}

// Gate is what a worker asks before it takes work or publishes: the
// check-ins, which know whether it is paused and which leases it was told
// to drop.
type Gate interface {
	MayAsk(ctx context.Context) (bool, string)
	MayPublish(ctx context.Context, lease, what string) error
}

// BuildsConfig are a worker's builds: its name, its conductor's desk and
// the gate before taking work and publishing, how many tickets it builds
// at once and its repos, how often it asks for work (zero is
// DefaultCheckIn), and the steps of one build. Prepare makes the ticket's
// worktree, from the ticket's branch as last pushed or else its base, and
// gives what removes it; Build has the builder build in it and commit,
// giving the head; Publish sends the branch to the remote. Nil log
// discards.
type BuildsConfig struct {
	Machine string
	Desk    WorkDesk
	Gate    Gate
	Slots   int
	Repos   []string
	Every   time.Duration
	Prepare func(ctx context.Context, g workerproto.WorkGrant) (dir string, remove func(), err error)
	Build   func(ctx context.Context, dir string, g workerproto.WorkGrant) (head string, err error)
	Publish func(ctx context.Context, dir, branch string) error
	// Job, when set, does a whole grant, build or review, and gives its
	// result, in place of Prepare, Build, Publish and Review.
	Job func(ctx context.Context, g workerproto.WorkGrant) workerproto.Result
	// Review runs the review gate alone in dir, on the branch as pushed,
	// for a grant whose task is a review, sending each record
	// the gate keeps, such as its findings, through record. Nil is a
	// worker that cannot review, which refuses such grants.
	Review func(ctx context.Context, dir string, g workerproto.WorkGrant, record func(ctx context.Context, kind, body string)) (ReviewOutcome, error)
	// Patience is how long a result a drop cuts off is sent again (zero
	// is DefaultPatience).
	Patience time.Duration
	Log      *slog.Logger
}

// ReviewOutcome is how a review gate run alone on a worker went: the head
// it reviewed, whether it passed, and why.
type ReviewOutcome struct {
	Head   string
	Passed bool
	Why    string
}

// Builds builds the tickets the conductor grants this worker: it asks for
// work while it has a free slot and is not paused, builds each ticket in
// its own worktree, publishes its branch only while the conductor says it
// still holds the lease, and sends the result. A lease the conductor takes
// back stops its build, which then publishes and reports nothing.
type Builds struct {
	cfg BuildsConfig

	mu      sync.Mutex
	running map[string]context.CancelFunc // lease: what stops its build
	wg      sync.WaitGroup
}

// NewBuilds is a worker's builds with cfg.
func NewBuilds(cfg BuildsConfig) *Builds {
	if cfg.Every <= 0 {
		cfg.Every = DefaultCheckIn
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Builds{cfg: cfg, running: map[string]context.CancelFunc{}}
}

// Leases are the leases of the builds running now.
func (b *Builds) Leases() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.running))
	for l := range b.running {
		out = append(out, l)
	}
	slices.Sort(out)
	return out
}

// Busy is how many builds run now.
func (b *Builds) Busy() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.running)
}

// Drop stops the build under a lease the conductor took back.
func (b *Builds) Drop(_ context.Context, l workerproto.LeaseRevoked) {
	b.mu.Lock()
	stop := b.running[l.Lease]
	b.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// Run asks for work every interval until ctx ends, then waits for the
// builds it started to stop.
func (b *Builds) Run(ctx context.Context) {
	t := time.NewTicker(b.cfg.Every)
	defer t.Stop()
	for {
		if err := b.Once(ctx); err != nil && ctx.Err() == nil {
			b.cfg.Log.Warn("could not ask the conductor for work", "err", err)
		}
		select {
		case <-ctx.Done():
			b.wg.Wait()
			return
		case <-t.C:
		}
	}
}

// Once asks for one ticket when a slot is free and the gate allows, and
// starts building it.
func (b *Builds) Once(ctx context.Context) error {
	free := b.cfg.Slots - b.Busy()
	if free <= 0 {
		return nil
	}
	if ok, why := b.cfg.Gate.MayAsk(ctx); !ok {
		b.cfg.Log.Debug("not asking for work", "why", why)
		return nil
	}
	g, err := b.cfg.Desk.Work(ctx, workerproto.WorkRequest{Machine: b.cfg.Machine, Slots: free, Repos: b.cfg.Repos})
	if err != nil || g == nil {
		return err //nolint:wrapcheck // the client says what it sent
	}
	// stop is called by end when the build returns, or by Drop.
	bctx, stop := context.WithCancel(ctx) //nolint:gosec // G118: end calls it
	b.mu.Lock()
	b.running[g.Lease] = stop
	b.mu.Unlock()
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		defer b.end(g.Lease)
		b.build(bctx, *g)
	}()
	return nil
}

// end forgets a lease's build.
func (b *Builds) end(lease string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if stop := b.running[lease]; stop != nil {
		stop()
	}
	delete(b.running, lease)
}

// build builds one granted ticket and reports how it went.
func (b *Builds) build(ctx context.Context, g workerproto.WorkGrant) {
	log := b.cfg.Log.With("ticket", g.Ticket.Key, "lease", g.Lease)
	if g.Task == workerproto.TaskReview {
		log.Info("reviewing a ticket the conductor granted", "branch", g.Plan.Branch)
	} else {
		log.Info("building a ticket the conductor granted", "branch", g.Plan.Branch)
	}
	b.event(ctx, g, cdesk.EventStarted, map[string]string{"machine": b.cfg.Machine, "branch": g.Plan.Branch})
	r := b.outcome(ctx, g, log)
	if ctx.Err() != nil {
		// Taken back, or this worker is stopping: the conductor has its
		// work from the last push and wants nothing more for the lease.
		log.Warn("the build stopped before it finished", "err", context.Cause(ctx))
		return
	}
	// Sent again through a drop: a result lost would leave the lease
	// unreported, and the conductor would take the finished ticket back.
	ferr := persist(ctx, b.cfg.Every, DefaultCheckIn, b.cfg.Patience, context.WithTimeout, func(ctx context.Context) error {
		return b.cfg.Desk.Finish(ctx, r)
	})
	if ferr != nil {
		log.Warn("could not send the build's result to the conductor", "err", ferr)
	}
}

// outcome does g's task, a review alone or else a build, and says how it
// ended.
func (b *Builds) outcome(ctx context.Context, g workerproto.WorkGrant, log *slog.Logger) workerproto.Result {
	r := workerproto.Result{Lease: g.Lease, Ticket: g.Ticket.Key, Outcome: workerproto.OutcomeDone, Branch: g.Plan.Branch}
	if b.cfg.Job != nil {
		return b.cfg.Job(ctx, g)
	}
	if g.Task == workerproto.TaskReview {
		return b.reviewed(ctx, g, r, log)
	}
	head, err := b.steps(ctx, g)
	r.Head = head
	switch {
	case errors.Is(err, ErrHeld):
		r.Outcome, r.Why = workerproto.OutcomeHeld, err.Error()
		log.Warn("the build stopped for a person", "err", err)
	case err != nil:
		r.Outcome, r.Why = workerproto.OutcomeFailed, err.Error()
		log.Warn("the build failed", "err", err)
	}
	return r
}

// reviewed runs g's review gate alone on the branch as pushed, with no
// builder, and pushes nothing: its findings go to the conductor
// as they are recorded, and r ends done when the gate passed, stalled
// saying why when it did not.
func (b *Builds) reviewed(ctx context.Context, g workerproto.WorkGrant, r workerproto.Result, log *slog.Logger) workerproto.Result {
	if b.cfg.Review == nil {
		r.Outcome, r.Why = workerproto.OutcomeRefused, b.cfg.Machine+" cannot run a review gate alone"
		return r
	}
	dir, remove, err := b.cfg.Prepare(ctx, g)
	if err != nil {
		r.Outcome, r.Why = workerproto.OutcomeFailed, fmt.Sprintf("prepare %s's worktree: %v", g.Ticket.Key, err)
		return r
	}
	defer remove()
	out, err := b.cfg.Review(ctx, dir, g, func(ctx context.Context, kind, body string) { b.record(ctx, g, kind, body) })
	r.Head, r.Why = out.Head, out.Why
	switch {
	case err != nil:
		r.Outcome, r.Why = workerproto.OutcomeFailed, fmt.Sprintf("review %s: %v", g.Ticket.Key, err)
		log.Warn("the review failed", "err", err)
	case !out.Passed:
		r.Outcome = workerproto.OutcomeStalled
		log.Info("the review gate did not pass", "why", out.Why)
	}
	return r
}

// steps prepares the worktree, builds in it and publishes the branch, the
// last only while the conductor says this worker holds the lease.
func (b *Builds) steps(ctx context.Context, g workerproto.WorkGrant) (string, error) {
	dir, remove, err := b.cfg.Prepare(ctx, g)
	if err != nil {
		return "", fmt.Errorf("prepare %s's worktree: %w", g.Ticket.Key, err)
	}
	defer remove()
	head, err := b.cfg.Build(ctx, dir, g)
	if err != nil {
		return "", fmt.Errorf("build %s: %w", g.Ticket.Key, err)
	}
	if err := b.cfg.Gate.MayPublish(ctx, g.Lease, workerproto.PublishBranch); err != nil {
		return "", err //nolint:wrapcheck // it says the conductor refused, and why
	}
	if err := b.cfg.Publish(ctx, dir, g.Plan.Branch); err != nil {
		return "", fmt.Errorf("publish %s: %w", g.Plan.Branch, err)
	}
	b.event(ctx, g, cdesk.EventPushed, map[string]string{"branch": g.Plan.Branch, "head": head})
	return head, nil
}

// event tells the conductor a step of a build, by the kinds the
// conductor's desk keeps on the ticket with a JSON detail, logging a
// failure only.
func (b *Builds) event(ctx context.Context, g workerproto.WorkGrant, what string, detail map[string]string) {
	raw, err := json.Marshal(detail)
	if err != nil {
		b.cfg.Log.Warn("encode a build's step", "ticket", g.Ticket.Key, "event", what, "err", err)
		return
	}
	b.record(ctx, g, what, string(raw))
}

// record tells the conductor one event of g with its JSON body, such as
// the review gate's findings, logging a failure only.
func (b *Builds) record(ctx context.Context, g workerproto.WorkGrant, what, body string) {
	e := workerproto.EventReport{Lease: g.Lease, Ticket: g.Ticket.Key, At: time.Now().UTC(), Event: what, Detail: body}
	if err := b.cfg.Desk.Event(ctx, e); err != nil {
		b.cfg.Log.Warn("could not tell the conductor a build's step", "ticket", g.Ticket.Key, "event", what, "err", err)
	}
}
