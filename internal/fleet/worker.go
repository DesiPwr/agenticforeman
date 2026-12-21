package fleet

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// DefaultSelfTestEvery is how often a paused worker tests itself.
const DefaultSelfTestEvery = time.Minute

// Conductor is a worker's way to its conductor's watch. *Client is one.
type Conductor interface {
	CheckIn(ctx context.Context, hb workerproto.Heartbeat) (workerproto.CheckInAnswer, error)
	GoingAway(ctx context.Context, g workerproto.GoingAway) error
	SelfTest(ctx context.Context, st workerproto.SelfTest) error
	Publish(ctx context.Context, p workerproto.Publish) error
}

// CheckInsConfig are a worker's check-ins: its name, its conductor, how
// often it checks in (zero is DefaultCheckIn), the leases it holds and
// its busy slots now, what stops a ticket's work when the conductor says
// to drop its lease, its self-test (nil runs none) and how often to run
// it while paused (zero is DefaultSelfTestEvery), its clock and log.
type CheckInsConfig struct {
	Machine   string
	Conductor Conductor
	Every     time.Duration
	Leases    func() []string
	Busy      func() int
	Drop      func(ctx context.Context, l workerproto.LeaseRevoked)
	Test      func(ctx context.Context) []workerproto.Check
	TestEvery time.Duration
	// Patience is how long a call a drop cuts off is tried again before
	// it counts as refused (zero is DefaultPatience).
	Patience time.Duration
	// Timeout limits one call to the conductor (a check-in, a self-test
	// report, going away) to d. Nil is context.WithTimeout: real time. A
	// test on a fake clock gives one driven by that clock, so a slow
	// machine never cuts off a call the clock has not timed out.
	Timeout func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc)
	Now     func() time.Time
	Log     *slog.Logger
}

// CheckIns keeps a worker checking in with its conductor: every few
// seconds it says it is there and which leases it holds, drops those the
// conductor took back, stops asking for work while paused and tests itself
// then, and says it is going away when it stops.
type CheckIns struct {
	cfg CheckInsConfig

	mu       sync.Mutex
	paused   string
	lastTest time.Time
	dropped  map[string]bool
}

// NewCheckIns is a worker's check-ins with cfg.
func NewCheckIns(cfg CheckInsConfig) *CheckIns {
	if cfg.Every <= 0 {
		cfg.Every = DefaultCheckIn
	}
	if cfg.TestEvery <= 0 {
		cfg.TestEvery = DefaultSelfTestEvery
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Timeout == nil {
		cfg.Timeout = context.WithTimeout
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.Leases == nil {
		cfg.Leases = func() []string { return nil }
	}
	if cfg.Busy == nil {
		cfg.Busy = func() int { return 0 }
	}
	return &CheckIns{cfg: cfg, dropped: map[string]bool{}}
}

// Name names the check-ins among a worker's background tasks.
func (c *CheckIns) Name() string { return "check-ins" }

// MayAsk says whether the worker may ask for work: not while paused.
func (c *CheckIns) MayAsk(context.Context) (bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paused != "" {
		return false, "paused: " + c.paused
	}
	return true, ""
}

// Once checks in now, waiting at most one check-in interval for the
// answer, and acts on it.
func (c *CheckIns) Once(ctx context.Context) error {
	cctx, cancel := c.cfg.Timeout(ctx, c.cfg.Every)
	defer cancel()
	ans, err := c.cfg.Conductor.CheckIn(cctx, workerproto.Heartbeat{
		Machine: c.cfg.Machine, At: c.cfg.Now().UTC(), SlotsBusy: c.cfg.Busy(), Leases: c.cfg.Leases(),
	})
	if err != nil {
		return err //nolint:wrapcheck // the client says what it sent
	}
	for _, l := range ans.Drop {
		c.drop(ctx, l)
	}
	c.setPaused(ans.Paused)
	if ans.SelfTest {
		return c.selfTest(ctx)
	}
	return nil
}

// drop stops a lease's work, once.
func (c *CheckIns) drop(ctx context.Context, l workerproto.LeaseRevoked) {
	c.mu.Lock()
	seen := c.dropped[l.Lease]
	c.dropped[l.Lease] = true
	c.mu.Unlock()
	if seen {
		return
	}
	c.cfg.Log.Warn("the conductor took a ticket back; this machine stops its work and pushes nothing more for it",
		"ticket", l.Ticket, "lease", l.Lease, "why", l.Why)
	if c.cfg.Drop != nil {
		c.cfg.Drop(ctx, l)
	}
}

func (c *CheckIns) setPaused(why string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if why != c.paused {
		c.cfg.Log.Info("worker pause", "paused", why != "", "why", why)
	}
	c.paused = why
}

// selfTest runs and reports the self-test, at most once per interval.
func (c *CheckIns) selfTest(ctx context.Context) error {
	if c.cfg.Test == nil {
		return nil
	}
	now := c.cfg.Now()
	c.mu.Lock()
	due := c.lastTest.IsZero() || now.Sub(c.lastTest) >= c.cfg.TestEvery
	if due {
		c.lastTest = now
	}
	c.mu.Unlock()
	if !due {
		return nil
	}
	st := workerproto.SelfTest{Machine: c.cfg.Machine, At: now.UTC(), Checks: c.cfg.Test(ctx)}
	cctx, cancel := c.cfg.Timeout(ctx, c.cfg.Every)
	defer cancel()
	return c.cfg.Conductor.SelfTest(cctx, st) //nolint:wrapcheck // the client says what it sent
}

// MayPublish says whether this machine may push a ticket's branch or open
// its pull request (what is workerproto.PublishBranch or PublishPullRequest)
// for lease: nil only when the conductor says it still holds it. A lease
// it was told to drop is refused at once, and so is a conductor's no. A
// conductor it cannot reach is asked again until Patience runs out, so a
// drop shorter than the timeout changes nothing, while a worker cut off
// for longer, whose work has moved, publishes nothing.
func (c *CheckIns) MayPublish(ctx context.Context, lease, what string) error {
	c.mu.Lock()
	dropped := c.dropped[lease]
	c.mu.Unlock()
	if dropped {
		return fmt.Errorf("%w: the conductor took lease %s back", ErrNotHeld, lease)
	}
	ask := workerproto.Publish{Machine: c.cfg.Machine, Lease: lease, What: what}
	err := persist(ctx, c.cfg.Every, c.cfg.Every, c.cfg.Patience, c.cfg.Timeout, func(ctx context.Context) error {
		return c.cfg.Conductor.Publish(ctx, ask) //nolint:wrapcheck // wrapped below
	})
	if err != nil {
		return fmt.Errorf("the conductor did not allow this machine to %s for lease %s: %w", publishing(what), lease, err)
	}
	return nil
}

// Away tells the conductor this machine is about to go away, so its work
// is taken back at once.
func (c *CheckIns) Away(ctx context.Context, why string) error {
	cctx, cancel := c.cfg.Timeout(ctx, c.cfg.Every)
	defer cancel()
	return c.cfg.Conductor.GoingAway(cctx, workerproto.GoingAway{Machine: c.cfg.Machine, At: c.cfg.Now().UTC(), Why: why}) //nolint:wrapcheck // as above
}

// Run checks in every interval until ctx ends, then says the machine is
// going away. sleep, when not nil, carries word that the machine is about
// to sleep or have its lid closed (SleepWatch), passed on at once; it
// then checks in no more, so a last check-in before it sleeps does not
// bring it back online, until sleep carries "" as it wakes.
func (c *CheckIns) Run(ctx context.Context, sleep <-chan string) {
	t := time.NewTicker(c.cfg.Every)
	defer t.Stop()
	away := false
	for {
		if !away {
			if err := c.Once(ctx); err != nil && ctx.Err() == nil {
				c.cfg.Log.Warn("could not check in with the conductor", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			if err := c.Away(context.WithoutCancel(ctx), "this machine's afm is stopping"); err != nil {
				c.cfg.Log.Warn("could not tell the conductor this machine is stopping", "err", err)
			}
			return
		case why := <-sleep:
			away = c.sleeping(ctx, why)
		case <-t.C:
		}
	}
}

// sleeping passes on word that the machine is about to sleep, or notes
// that it is awake ("" why), and says whether it is going away.
func (c *CheckIns) sleeping(ctx context.Context, why string) bool {
	if why == "" {
		c.cfg.Log.Info("this machine is awake again; it checks in")
		return false
	}
	if err := c.Away(ctx, why); err != nil {
		c.cfg.Log.Warn("could not tell the conductor this machine is going to sleep", "err", err)
	}
	return true
}
