package link

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// KeeperOptions are a worker's: its machine name, its link client, every
// address it has, the afm it runs and its pack, how many tickets it holds
// now, where to ask for the conductor when it cannot be reached (nil asks
// nowhere), how to install an afm tag and start again on it, how often to
// report (default thirty seconds), and its log.
type KeeperOptions struct {
	Machine    string
	Client     *Client
	Addresses  []string
	AFMVersion string
	Pack       *Pack
	Busy       func() int
	Beacons    func() []string
	Update     func(ctx context.Context, tag string) error
	Every      time.Duration
	Log        *slog.Logger
}

// Keeper keeps a worker on its conductor: it reports its addresses, route
// and versions, finds the conductor again when it moved, and keeps this
// machine on the conductor's afm and pack, finishing what it holds before
// it updates. The worker asks for work only while MayWork says so.
type Keeper struct {
	o KeeperOptions

	mu  sync.Mutex
	may bool
	why string
}

// NewKeeper is a keeper with o.
func NewKeeper(o KeeperOptions) *Keeper {
	if o.Every <= 0 {
		o.Every = 30 * time.Second
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Busy == nil {
		o.Busy = func() int { return 0 }
	}
	return &Keeper{o: o, why: "this machine has not reached the conductor yet"}
}

// MayWork says whether the worker may ask for work now, and why not.
func (k *Keeper) MayWork() (bool, string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.may, k.why
}

func (k *Keeper) set(may bool, why string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.may != may || k.why != why {
		k.o.Log.Info("worker link", "may_work", may, "why", why)
	}
	k.may, k.why = may, why
}

// Run keeps the link until ctx ends: it watches the route in use and
// reports every so often.
func (k *Keeper) Run(ctx context.Context) {
	go k.o.Client.Dialer().Watch(ctx)
	t := time.NewTicker(k.o.Every)
	defer t.Stop()
	for {
		if _, err := k.Once(ctx); err != nil && ctx.Err() == nil {
			k.o.Log.Warn("the worker could not reach its conductor", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Once reports to the conductor and acts on its answer: it updates afm or
// the pack when they differ from the conductor's and it holds no ticket.
func (k *Keeper) Once(ctx context.Context) (Answer, error) {
	ours := Versions{AFM: k.o.AFMVersion, Pack: k.o.Pack.Current(ctx)}
	ans, err := k.report(ctx, ours)
	if err != nil {
		k.set(false, err.Error())
		return Answer{}, err
	}
	switch {
	case ans.Conductor.AFM != ours.AFM:
		k.updateAFM(ctx, ans)
	case ans.Conductor.Pack != ours.Pack:
		return k.updatePack(ctx, ans)
	default:
		k.set(ans.Work, ans.Why)
	}
	return ans, nil
}

// report sends this machine's report, looking for the conductor again
// when none of its known addresses works.
func (k *Keeper) report(ctx context.Context, ours Versions) (Answer, error) {
	rep := Report{Machine: k.o.Machine, Addresses: k.o.Addresses, Versions: ours, Busy: k.o.Busy()}
	ans, err := k.o.Client.Report(ctx, rep)
	if !errors.Is(err, ErrNoRoute) || k.o.Beacons == nil {
		return ans, err
	}
	if _, ferr := k.o.Client.Dialer().Find(ctx, k.o.Beacons()); ferr != nil {
		return Answer{}, fmt.Errorf("%w; looking for it again by its key: %w", err, ferr)
	}
	return k.o.Client.Report(ctx, rep)
}

// draining says what the worker waits for before it updates, or "" when
// it holds no ticket.
func (k *Keeper) draining(to string) string {
	n := k.o.Busy()
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("this machine takes no new work: it finishes the %d %s it holds, then updates to %s", n, tickets(n), to)
}

func tickets(n int) string {
	if n == 1 {
		return "ticket"
	}
	return "tickets"
}

func (k *Keeper) updateAFM(ctx context.Context, ans Answer) {
	to := ans.Conductor.AFM
	if why := k.draining("afm " + to); why != "" {
		k.set(false, why)
		return
	}
	k.set(false, "updating this machine to afm "+to)
	if k.o.Update == nil {
		k.set(false, fmt.Sprintf("the conductor runs afm %s: this machine cannot update itself, so its owner installs %s", to, to))
		return
	}
	// On success the updated afm starts in this one's place and rejoins, so
	// in real use Update does not return.
	if err := k.o.Update(ctx, to); err != nil {
		k.set(false, fmt.Sprintf("update this machine to afm %s: %v", to, err))
	}
}

func (k *Keeper) updatePack(ctx context.Context, ans Answer) (Answer, error) {
	to := ans.Conductor.Pack
	if why := k.draining("pack " + to); why != "" {
		k.set(false, why)
		return ans, nil
	}
	if err := k.o.Pack.Sync(ctx, to); err != nil {
		k.set(false, fmt.Sprintf("the conductor has pack %s and this machine could not update to it (%v): its owner fetches and renders pack %s", to, err, to))
		return ans, nil
	}
	ours := Versions{AFM: k.o.AFMVersion, Pack: k.o.Pack.Current(ctx)}
	again, err := k.report(ctx, ours)
	if err != nil {
		k.set(false, err.Error())
		return Answer{}, err
	}
	k.set(again.Work, again.Why)
	return again, nil
}
