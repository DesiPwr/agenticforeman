package app

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// epicReads is the one read of tickets' epics from the tracker going at a
// time; reading is closed when it ends.
type epicReads struct {
	mu      sync.Mutex
	reading chan struct{}
}

// ticketEpics is the epic of each of keys, "" for none, as the tracker
// last reported it, by key. Those never reported are read from the tracker
// and kept, waiting for the read until deadline, so Home answers however
// slow the tracker is; keys still unread then are absent and are read
// again at the next call.
func (b *backend) ticketEpics(ctx context.Context, keys []string, deadline time.Time) (map[string]string, error) {
	keys = slices.Compact(slices.Sorted(slices.Values(keys)))
	kept, err := b.st.TicketEpics(ctx, keys)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	// DeleteFunc edits in place, so it works on a copy: keys is read again
	// below, saved keys and all.
	missing := slices.DeleteFunc(slices.Clone(keys), func(k string) bool { _, ok := kept[k]; return ok })
	if len(missing) == 0 || b.cfg.Ready == nil {
		return kept, nil
	}
	b.awaitEpicRead(ctx, missing, deadline)
	return b.st.TicketEpics(ctx, keys) //nolint:wrapcheck // the store says what it was doing
}

// awaitEpicRead starts a read of keys' epics unless one is going, and waits
// for the one going until deadline.
func (b *backend) awaitEpicRead(ctx context.Context, keys []string, deadline time.Time) {
	r := &b.epicReads
	r.mu.Lock()
	if r.reading == nil {
		r.reading = make(chan struct{})
		go func(done chan struct{}) {
			defer func() {
				r.mu.Lock()
				r.reading = nil
				r.mu.Unlock()
				close(done)
			}()
			if err := b.readTicketEpics(context.WithoutCancel(ctx), keys); err != nil {
				b.cfg.Log.Warn("read tickets' epics for Home", "tickets", len(keys), "err", err)
			}
		}(r.reading)
	}
	reading := r.reading
	r.mu.Unlock()

	wait := time.NewTimer(time.Until(deadline))
	defer wait.Stop()
	select {
	case <-reading:
	case <-wait.C:
	case <-ctx.Done():
	}
}

// readTicketEpics asks the tracker for keys in one keyed read and keeps the
// epic of each it could read.
func (b *backend) readTicketEpics(ctx context.Context, keys []string) error {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	p := b.cfg.Pack
	rl, err := b.cfg.Ready(p)
	if err != nil {
		return fmt.Errorf("open the tracker: %w", err)
	}
	set, err := rl.ListReady(ctx, tracker.Query{Team: p.Tracker.Team, State: p.Statuses.Ready, Keys: keys})
	if err != nil {
		return fmt.Errorf("list %d tickets: %w", len(keys), err)
	}
	epics := map[string]string{}
	for _, t := range setTickets(set) {
		epics[t.Key] = t.Project
	}
	for _, t := range set.LeftOut {
		if t.Reason != tracker.ReasonUnreadable {
			epics[t.Key] = t.Project
		}
	}
	return b.st.SaveTicketEpics(ctx, epics) //nolint:wrapcheck // the store says what it was doing
}
