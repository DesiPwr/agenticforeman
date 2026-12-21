package checkrun

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventCancelled says an operator's afm hold stopped a request's check, or
// refused it: its body is a Cancelled.
const EventCancelled = "check_cancelled"

// Cancelled is a request the operator's hold of Ticket stopped or refused,
// and who held it.
type Cancelled struct {
	Request int64     `json:"request"`
	Ticket  string    `json:"ticket"`
	Name    string    `json:"name"`
	HeldBy  string    `json:"held_by"`
	At      time.Time `json:"at"`
}

// heldStop is the cause a held ticket's check is stopped with.
type heldStop struct{ by string }

func (h heldStop) Error() string { return h.by + " held the ticket with afm hold" }

// held reports whether the operator holds key now, and who.
func (r *Runner) held(ctx context.Context, key string) (string, bool) {
	if r.cfg.Held == nil {
		return "", false
	}
	return r.cfg.Held(ctx, key)
}

// untilHeld is ctx for one of key's checks, ended at the runner's next poll
// after the operator holds key, so its process group is killed or its
// container stopped, and whatever waits for the disk, the check queue or
// the next round of a repeat goes no further. stop ends the watch.
func (r *Runner) untilHeld(ctx context.Context, key string) (context.Context, func()) {
	hctx, cancel := context.WithCancelCause(ctx)
	if r.cfg.Held == nil {
		return hctx, func() { cancel(nil) }
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(r.cfg.Poll)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-hctx.Done():
				return
			case <-t.C:
			}
			if by, held := r.cfg.Held(hctx, key); held {
				cancel(heldStop{by: by})
				return
			}
		}
	}()
	return hctx, func() {
		close(done)
		cancel(nil)
	}
}

// heldStopped is who held the ticket when that stopped ctx's check.
func heldStopped(ctx context.Context) (string, bool) {
	var h heldStop
	if errors.As(context.Cause(ctx), &h) {
		return h.by, true
	}
	return "", false
}

// heldOutput says the operator's hold stopped, or refused, request q of
// key, ahead of what the check printed before it was stopped.
func heldOutput(key, by string, ran bool, out string) string {
	if !ran {
		return fmt.Sprintf("afm did not run it: %s held %s with afm hold, so its checks do not run until afm resume brings it back.", by, key)
	}
	return tail(fmt.Sprintf("stopped: %s held %s with afm hold, which stops its running checks; afm resume brings it back.\n%s", by, key, out))
}

// cancelHeld records that the operator's hold stopped or refused request id.
func (r *Runner) cancelHeld(ctx context.Context, key string, id int64, name, by string) {
	r.record(ctx, key, EventCancelled, Cancelled{Request: id, Ticket: key, Name: name, HeldBy: by, At: r.cfg.Now()})
	r.cfg.Log.Info("the operator's hold stopped a check", "ticket", key, "request", id, "check", name, "held_by", by)
}

// requestName is what a request asks for, before it is resolved.
func requestName(q Request) string {
	return cmp.Or(q.Check, "test "+q.Test)
}

// refuseHeld is the result of a request filed while its ticket is held:
// nothing runs.
func (r *Runner) refuseHeld(ctx context.Context, e store.Event, q Request, by string) Result {
	name := requestName(q)
	r.cancelHeld(ctx, e.Subject, e.ID, name, by)
	return Result{Name: name, Output: heldOutput(e.Subject, by, false, ""), At: r.cfg.Now()}
}
