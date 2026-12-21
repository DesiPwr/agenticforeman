package capacity

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// DefaultReportEvery is how often a worker reports its resources.
const DefaultReportEvery = 30 * time.Second

// Reporter is a worker reporting its resources to the conductor:
// Read takes one reading, Send delivers it. How a worker signs in and
// reaches the conductor is Send's, so the parts that connect machines plug
// in there. It fills in the time, the round trip of its previous report
// and when the machine last woke: a gap of over three intervals between
// readings means it slept.
type Reporter struct {
	Read  func(ctx context.Context) (*workerproto.Resources, error)
	Send  func(ctx context.Context, r *workerproto.Resources) error
	Every time.Duration
	Now   func() time.Time
	Log   *slog.Logger

	last      time.Time // when the previous reading was taken
	roundTrip time.Duration
	wokeAt    time.Time
}

func (r *Reporter) every() time.Duration { return cmp.Or(r.Every, DefaultReportEvery) }

func (r *Reporter) now() time.Time {
	if r.Now == nil {
		return time.Now()
	}
	return r.Now()
}

// Run reports now and every interval until ctx ends; a report that fails
// is logged and the next one tried.
func (r *Reporter) Run(ctx context.Context) {
	t := time.NewTicker(r.every())
	defer t.Stop()
	for {
		if err := r.Once(ctx); err != nil && ctx.Err() == nil && r.Log != nil {
			r.Log.Warn("report this machine's resources to the conductor", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Once takes one reading and sends it.
func (r *Reporter) Once(ctx context.Context) error {
	if r.Read == nil || r.Send == nil {
		return errors.New("report resources: no reader or sender")
	}
	// The wall clock alone: Go's monotonic reading stops while the machine
	// sleeps on macOS and Linux, so a sleep would read as one interval.
	at := r.now().Round(0)
	if !r.last.IsZero() && at.Sub(r.last) > 3*r.every() {
		r.wokeAt = at
	}
	r.last = at
	m, err := r.Read(ctx)
	if err != nil {
		return fmt.Errorf("read this machine's resources: %w", err)
	}
	m.At, m.WokeAt, m.RoundTripMS = at, r.wokeAt, int(r.roundTrip.Milliseconds())
	sent := r.now()
	if err := r.Send(ctx, m); err != nil {
		return fmt.Errorf("send this machine's resources: %w", err)
	}
	r.roundTrip = r.now().Sub(sent)
	return nil
}
