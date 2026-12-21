package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// pinsByTicket are every ticket's pin, by key.
func (b *backend) pinsByTicket(ctx context.Context) (map[string]store.Pin, error) {
	ps, err := b.st.ListPins(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	out := make(map[string]store.Pin, len(ps))
	for _, p := range ps {
		out[p.Ticket] = p
	}
	return out, nil
}

// withPin is t with its pin, if it has one.
func (b *backend) withPin(ctx context.Context, t api.Ticket) (api.Ticket, error) {
	p, err := b.st.TicketPin(ctx, t.Key)
	if errors.Is(err, store.ErrNotFound) {
		return t, nil
	}
	if err != nil {
		return api.Ticket{}, err //nolint:wrapcheck // as above
	}
	t.Pin, t.PinnedBy = p.Machine, p.By
	return t, nil
}

// withPins is ts with each pinned ticket's pin, and the line afm status
// gives on them, "" with none.
func (b *backend) withPins(ctx context.Context, ts []api.Ticket) ([]api.Ticket, string, error) {
	pins, err := b.pinsByTicket(ctx)
	if err != nil {
		return nil, "", err
	}
	var lines []string
	for i := range ts {
		p, ok := pins[ts[i].Key]
		if !ok {
			continue
		}
		ts[i].Pin, ts[i].PinnedBy = p.Machine, p.By
		lines = append(lines, fmt.Sprintf("%s to %s", p.Ticket, p.Machine))
	}
	if len(lines) == 0 {
		return ts, "", nil
	}
	return ts, fmt.Sprintf("\nPinned: %s (each builds there alone; afm resume <ticket> --on any removes the pin)\n", strings.Join(lines, ", ")), nil
}

// pinnedWaits are the run's tickets waiting for the machine they are
// pinned to, saying which and why.
func pinnedWaits(r store.Run, tickets []store.Ticket) []api.InboxItem {
	var out []api.InboxItem
	for _, t := range tickets {
		if t.State == scheduler.StateQueued && strings.HasPrefix(t.Waits, scheduler.WaitPinned) {
			out = append(out, api.InboxItem{Kind: api.InboxPinned, Subject: t.Key, RunID: r.ID, Ticket: t.Key, Reason: t.Waits, Text: t.Waits})
		}
	}
	return out
}

// optionUnpin is the feed option that removes a waiting ticket's pin, as
// afm resume <ticket> --on any does.
const optionUnpin = "unpin"

// dressPinned fills the feed item of a ticket waiting for its pinned
// machine: what it waits for, and the option to give it back to placement.
func dressPinned(fi *api.FeedItem, it api.InboxItem) {
	machine, why, _ := strings.Cut(strings.TrimPrefix(it.Reason, scheduler.WaitPinned+" "), ": ")
	fi.Title = fmt.Sprintf("%s waits for %s, the machine it is pinned to", it.Ticket, machine)
	fi.Why = why
	fi.Options = []api.FeedOption{{ID: optionUnpin, Label: "Unpin", Undo: true,
		Why: fmt.Sprintf("placement chooses its machine again; from the command line: afm resume %s --on any", it.Ticket)}}
}

// takeUnpin removes the pin of a feed item's ticket.
func (b *backend) takeUnpin(ctx context.Context, it api.FeedItem, by string) (string, error) {
	res, err := b.Resume(ctx, api.RunRef(it.Run), it.Ticket, api.ResumeOptions{On: api.PinAny, By: by})
	if err != nil {
		return "", err
	}
	return res.Pinned, nil
}

// homePins are every pinned ticket for Home, each with its newest run and
// why it waits there, if it does.
func (b *backend) homePins(ctx context.Context) ([]api.PinnedTicket, error) {
	ps, err := b.st.ListPins(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	out := make([]api.PinnedTicket, 0, len(ps))
	for _, p := range ps {
		pt := api.PinnedTicket{Ticket: p.Ticket, Machine: p.Machine, By: p.By, At: p.CreatedAt}
		r, t, err := b.newestWith(ctx, p.Ticket)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return nil, err
		default:
			pt.Run, pt.Waits = r.ID, t.Waits
		}
		out = append(out, pt)
	}
	return slices.Clip(out), nil
}
