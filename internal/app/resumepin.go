package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// resumeOn pins key to o.On, or unpins it for "any", and resumes it when it
// is held or stalled. The machine is checked before anything
// changes; a ticket neither held nor stalled, such as one waiting for its
// pinned machine, only has its pin changed. The pin is changed before the
// resume, as the resume starts a run that places the ticket at once; a
// refused resume puts the pin it had back.
func (b *backend) resumeOn(ctx context.Context, ref api.RunRef, key string, o api.ResumeOptions) (api.ResumeResult, error) {
	if err := b.checkPinMachine(ctx, o.On); err != nil {
		return api.ResumeResult{}, err
	}
	_, _, _, err := b.heldTicket(ctx, ref, key)
	if err != nil && !errors.Is(err, api.ErrConflict) {
		return api.ResumeResult{}, err
	}
	held := err == nil
	before, err := b.st.TicketPin(ctx, key)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return api.ResumeResult{}, fmt.Errorf("read %s's pin before changing it: %w", key, err)
	}
	pinned, err := b.keepPin(ctx, key, o)
	if err != nil {
		return api.ResumeResult{}, err
	}
	res := api.ResumeResult{Ticket: key, By: o.By}
	if held {
		if res, err = b.resume(ctx, ref, key, o); err != nil {
			return res, errors.Join(err, b.restorePin(ctx, key, before))
		}
	}
	res.Pinned = pinned
	return res, nil
}

// restorePin puts back the pin key had before a refused resume changed
// it: before, or none when before names no machine.
func (b *backend) restorePin(ctx context.Context, key string, before store.Pin) error {
	var err error
	if before.Machine == "" {
		err = b.st.UnpinTicket(ctx, key)
	} else {
		err = b.st.PinTicket(ctx, before)
	}
	if err != nil {
		return fmt.Errorf("put %s's pin back after the resume was refused: %w", key, err)
	}
	return nil
}

// pinRunTickets pins each of a run's tickets to o.On, before the run builds
// any; a machine that can never build is refused, pinning none.
// A run with no On pins nothing.
func (b *backend) pinRunTickets(ctx context.Context, o api.RunOptions) error {
	if o.On == "" {
		return nil
	}
	if err := b.checkPinMachine(ctx, o.On); err != nil {
		return err
	}
	for _, key := range o.Tickets {
		// The run's options carry no name, so the pin is the operator's.
		if _, err := b.keepPin(ctx, key, api.ResumeOptions{On: o.On}); err != nil {
			return err
		}
	}
	return nil
}

// checkPinMachine refuses a pin to a machine that can never build: one
// that does not exist, or was removed or declined. "any" and the conductor
// always pass.
func (b *backend) checkPinMachine(ctx context.Context, machine string) error {
	if machine == api.PinAny || machine == scheduler.Conductor {
		return nil
	}
	m, err := b.st.MachineByName(ctx, machine)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("there is no machine named %s to pin to; name a worker, %s, or %s: %w",
			machine, scheduler.Conductor, api.PinAny, api.ErrInvalid)
	}
	if err != nil {
		return fmt.Errorf("read machine %s: %w", machine, err)
	}
	if m.State == store.MachineRemoved || m.State == store.MachineDeclined {
		return fmt.Errorf("%s was %s, so no ticket can be pinned to it: %w", machine, m.State, api.ErrInvalid)
	}
	return nil
}

// keepPin keeps key's pin to o.On, or removes it for "any", and says so.
func (b *backend) keepPin(ctx context.Context, key string, o api.ResumeOptions) (string, error) {
	by := cmp.Or(o.By, "operator")
	if o.On == api.PinAny {
		if err := b.st.UnpinTicket(ctx, key); err != nil {
			return "", err //nolint:wrapcheck // store errors say what failed
		}
		return fmt.Sprintf("%s unpinned %s: placement chooses its machine again", by, key), nil
	}
	if err := b.st.PinTicket(ctx, store.Pin{Ticket: key, Machine: o.On, By: by}); err != nil {
		return "", err //nolint:wrapcheck // as above
	}
	return fmt.Sprintf("%s pinned %s to %s: every turn of it builds there, and it waits while %s cannot take it", by, key, o.On, o.On), nil
}
