package api

import (
	"context"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/setup"
)

// setupEvery is how often the feed checks this server's setup again, and
// setupWait how long a feed read waits for a check under way.
const (
	setupEvery = 10 * time.Minute
	setupWait  = time.Second
)

// setupWatch keeps the last setup report for the feed, checking again in
// the background once it is setupEvery old: a check runs commands, so no
// feed read pays for it in full.
type setupWatch struct {
	mu      sync.Mutex
	report  setup.Report
	at      time.Time
	running chan struct{} // closed when the check under way ends; nil when none is
}

// setupItems are this server's failing setup checks, then its connections
// that are down, as feed items.
func (s *Server) setupItems(ctx context.Context) []FeedItem {
	return append(s.failingChecks(ctx), s.connectionItems(ctx)...)
}

// failingChecks are this server's failing setup checks as feed items.
func (s *Server) failingChecks(ctx context.Context) []FeedItem {
	if s.cfg.Setup == nil {
		return nil
	}
	r := s.setupW.read(ctx, s.cfg.Setup)
	var out []FeedItem
	for _, it := range r.Items {
		if it.State != setup.Missing {
			continue
		}
		out = append(out, FeedItem{ID: FeedSetup + ":" + it.Name, Kind: FeedSetup, Title: it.Name + " is not set up",
			Why: "a setup check fails on this server, which can stop work", Details: it.Fix})
	}
	return out
}

// read is the last report, starting a check when it is stale and waiting
// for one under way for at most setupWait.
func (w *setupWatch) read(ctx context.Context, check func(context.Context, func(setup.Report)) (setup.Report, error)) setup.Report {
	w.mu.Lock()
	if w.running == nil && time.Since(w.at) >= setupEvery {
		done := make(chan struct{})
		w.running = done
		bg := context.WithoutCancel(ctx)
		go func() {
			r, err := check(bg, nil)
			w.mu.Lock()
			defer w.mu.Unlock()
			if err == nil {
				w.report = r
			}
			w.at, w.running = time.Now(), nil
			close(done)
		}()
	}
	running := w.running
	w.mu.Unlock()
	if running != nil {
		select {
		case <-running:
		case <-time.After(setupWait):
		case <-ctx.Done():
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.report
}
