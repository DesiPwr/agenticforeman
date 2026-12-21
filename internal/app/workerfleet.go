package app

import (
	"context"
	"log/slog"
	"time"
)

// drainEvery is how often afm serve pauses draining machines whose running
// work finished, besides each read of Setup's list.
const drainEvery = 5 * time.Second

// drainSettler pauses draining machines whose work finished.
type drainSettler interface {
	SettleDrains(ctx context.Context) error
}

// settleDrains runs d's SettleDrains every every until ctx ends, logging
// a failed try and going on.
func settleDrains(ctx context.Context, d drainSettler, every time.Duration, log *slog.Logger) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := d.SettleDrains(ctx); err != nil && ctx.Err() == nil {
				log.Warn("pause drained worker machines", "err", err)
			}
		}
	}
}
