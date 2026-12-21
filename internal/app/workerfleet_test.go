package app

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

// countingSettler counts its calls, failing every one.
type countingSettler struct{ n atomic.Int32 }

func (c *countingSettler) SettleDrains(context.Context) error {
	c.n.Add(1)
	return errors.New("the store is busy")
}

// afm serve pauses draining machines whose work finished on a timer,
// going on past a failed try, and stops when its context ends.
func TestServeSettlesDrainsUntilItStops(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	c := &countingSettler{}
	done := make(chan struct{})
	go func() {
		settleDrains(ctx, c, time.Millisecond, slog.New(slog.DiscardHandler))
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for c.n.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("settled %d times in 5s; want it to go on after a failure", c.n.Load())
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("settleDrains did not stop when its context ended")
	}
}
