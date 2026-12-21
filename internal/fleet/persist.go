package fleet

import (
	"context"
	"errors"
	"time"
)

// DefaultPatience is how long a worker keeps asking the conductor again
// when a drop cuts a call off: the timeout after which the conductor
// counts the worker offline, so a drop shorter than that changes nothing.
const DefaultPatience = DefaultTimeout

// limit gives a context that ends after d, as context.WithTimeout does; a
// test gives one on its own clock (CheckInsConfig.Timeout).
type limit func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc)

// persist calls try until it succeeds, the conductor declines it
// (ErrDeclined), ctx ends or patience runs out, giving each call per by
// within and waiting every between them. It returns the last call's error.
func persist(ctx context.Context, every, per, patience time.Duration, within limit, try func(context.Context) error) error {
	if patience <= 0 {
		patience = DefaultPatience
	}
	pctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	t := time.NewTicker(every)
	defer t.Stop()
	var last error
	for {
		err := attempt(pctx, per, within, try)
		if err == nil || errors.Is(err, ErrDeclined) {
			return err
		}
		// An attempt that patience itself ended says only that patience ran
		// out: the attempt before it says why the conductor was not reached
		//. The tick and the end of patience can also be ready
		// together, and select picks either, so no attempt starts once
		// patience has run out.
		if pctx.Err() != nil {
			if last != nil {
				return last
			}
			return err
		}
		last = err
		select {
		case <-pctx.Done():
			return err
		case <-t.C:
		}
	}
}

// attempt is one call of try, given per by within.
func attempt(ctx context.Context, per time.Duration, within limit, try func(context.Context) error) error {
	actx, cancel := within(ctx, per)
	defer cancel()
	return try(actx)
}
