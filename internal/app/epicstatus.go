package app

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const (
	// statusTTL is how long a read of an epic's ticket statuses stands
	// before a page reads them again.
	statusTTL = 2 * time.Minute
	// statusWait is how long a page waits for a read before answering with
	// the statuses last known, so it answers within 300 ms however slow the
	// tracker is.
	statusWait = 200 * time.Millisecond
	// statusTimeout bounds one read, so a tracker that never answers does
	// not hold the next read back for ever.
	statusTimeout = time.Minute
)

// ticketStatuses keeps each epic's ticket statuses as last read from the
// tracker, for the server's life. Reads run apart from the request that
// starts them, one per epic at a time.
type ticketStatuses struct {
	now func() time.Time
	// wait is how long a page waits for a read: statusWait, but a test
	// sets its own so a loaded machine never decides what it sees.
	wait time.Duration

	mu    sync.Mutex
	epics map[string]*epicStatuses
}

// epicStatuses is one epic's last read: the keys it read, each one's
// status, when, why the latest attempt failed, and, while a read runs, a
// channel it closes when done.
type epicStatuses struct {
	keys    []string
	byKey   map[string]string
	at      time.Time
	err     string
	reading chan struct{}
}

// statusRead is what a page shows of an epic's ticket statuses.
type statusRead struct {
	byKey      map[string]string
	at         time.Time
	err        string
	refreshing bool
}

func newTicketStatuses() *ticketStatuses {
	return &ticketStatuses{now: time.Now, wait: statusWait, epics: map[string]*epicStatuses{}}
}

// epicStatuses reads the statuses of an epic's keys, from the last read
// while it is under statusTTL old and for the same keys, else from the
// tracker in one keyed ListReady. fresh reads the tracker whatever the last
// read's age. It waits for a read until deadline, then answers with what
// it last knew and says the read goes on.
func (b *backend) epicStatuses(ctx context.Context, epic string, keys []string, fresh bool, deadline time.Time) statusRead {
	if len(keys) == 0 || b.cfg.Ready == nil {
		return statusRead{}
	}
	s := b.statuses
	s.mu.Lock()
	e := s.epics[epic]
	if e == nil {
		e = &epicStatuses{}
		s.epics[epic] = e
	}
	stale := fresh || e.at.IsZero() || s.now().Sub(e.at) >= statusTTL || !slices.Equal(e.keys, keys)
	if stale && e.reading == nil {
		e.reading = make(chan struct{})
		go b.readStatuses(context.WithoutCancel(ctx), e, slices.Clone(keys))
	}
	reading := e.reading
	s.mu.Unlock()

	if reading != nil {
		wait := time.NewTimer(time.Until(deadline))
		defer wait.Stop()
		select {
		case <-reading:
		case <-wait.C:
		case <-ctx.Done():
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return statusRead{byKey: e.byKey, at: e.at, err: e.err, refreshing: e.reading != nil}
}

// readStatuses reads keys' statuses into e. A failure keeps what e last
// knew and records why.
func (b *backend) readStatuses(ctx context.Context, e *epicStatuses, keys []string) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	byKey, err := b.listStatuses(ctx, keys)
	s := b.statuses
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		e.err = err.Error()
		b.cfg.Log.Warn("read an epic's ticket statuses", "tickets", len(keys), "err", err)
	} else {
		e.keys, e.byKey, e.at, e.err = keys, byKey, s.now(), ""
	}
	close(e.reading)
	e.reading = nil
}

// listStatuses asks the tracker for every key's status in one call. A keyed
// ListReady lists each picked ticket somewhere in its set whatever its
// status; one the tracker cannot read has none.
func (b *backend) listStatuses(ctx context.Context, keys []string) (map[string]string, error) {
	p := b.cfg.Pack
	rl, err := b.cfg.Ready(p)
	if err != nil {
		return nil, fmt.Errorf("open the tracker: %w", err)
	}
	set, err := rl.ListReady(ctx, tracker.Query{Team: p.Tracker.Team, Project: p.Tracker.Project, State: p.Statuses.Ready, Keys: keys})
	if err != nil {
		return nil, fmt.Errorf("list the statuses of %d tickets: %w", len(keys), err)
	}
	out := make(map[string]string, len(keys))
	add := func(t tracker.Ticket) {
		if t.Status != "" {
			out[t.Key] = t.Status
		}
	}
	for _, t := range set.Ready {
		add(t)
	}
	for _, t := range set.Blocked {
		add(t.Ticket)
	}
	for _, t := range set.Held {
		add(t.Ticket)
	}
	for _, t := range set.LeftOut {
		add(t.Ticket)
	}
	return out, nil
}
