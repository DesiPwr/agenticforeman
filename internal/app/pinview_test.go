package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// pinnedWait is why DEV-40 waits in pinnedFixture.
const pinnedWait = scheduler.WaitPinned + " ann-mbp: it is not online, or not approved for this run's repo"

// pinnedFixture has DEV-40 pinned to ann-mbp by ana, queued waiting for it.
func pinnedFixture(t *testing.T) *backendFixture {
	t.Helper()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-40", State: scheduler.StateQueued, Waits: pinnedWait}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.PinTicket(ctx, store.Pin{Ticket: "DEV-40", Machine: "ann-mbp", By: "ana"}); err != nil {
		t.Fatal(err)
	}
	return f
}

// The pin shows on the ticket and in afm status, which says how to remove
// it, and the ticket says why it waits, naming the machine.
func TestAPinShowsOnTheTicketAndInStatus(t *testing.T) {
	t.Parallel()
	f := pinnedFixture(t)
	ctx := context.Background()
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-40")
	if err != nil || tk.Pin != "ann-mbp" || tk.PinnedBy != "ana" || tk.WaitReason != pinnedWait {
		t.Errorf("ticket = pin %q by %q waiting %q, %v; want ann-mbp by ana, waiting %q", tk.Pin, tk.PinnedBy, tk.WaitReason, err, pinnedWait)
	}
	st, err := f.b.RunStatus(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	i := slicesIndexKey(st.Tickets, "DEV-40")
	if i < 0 || st.Tickets[i].Pin != "ann-mbp" || !strings.Contains(st.Text, "Pinned: DEV-40 to ann-mbp") || !strings.Contains(st.Text, "--on any") {
		t.Errorf("status = %+v, text %q; want DEV-40 pinned to ann-mbp, saying how to unpin", st.Tickets, st.Text)
	}
}

func slicesIndexKey(ts []api.Ticket, key string) int {
	for i, x := range ts {
		if x.Key == key {
			return i
		}
	}
	return -1
}

// A ticket waiting for its pinned machine is in the inbox and the feed,
// naming it, and the feed's option unpins it.
func TestAPinnedWaitIsInTheInboxAndTheFeed(t *testing.T) {
	t.Parallel()
	f := pinnedFixture(t)
	ctx := context.Background()
	items, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	var item api.InboxItem
	for _, it := range items {
		if it.Ticket == "DEV-40" {
			item = it
		}
	}
	if item.Kind != api.InboxPinned || !strings.Contains(item.Text, "ann-mbp") {
		t.Errorf("inbox item of DEV-40 = %+v; want a pinned wait naming ann-mbp", item)
	}
	feed, err := f.b.Feed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var fi api.FeedItem
	for _, it := range feed.Items {
		if it.Ticket == "DEV-40" {
			fi = it
		}
	}
	if !strings.Contains(fi.Title, "DEV-40 waits for ann-mbp") || len(fi.Options) != 1 || fi.Options[0].ID != optionUnpin {
		t.Errorf("feed item of DEV-40 = %+v; want it waiting for ann-mbp, offering to unpin it", fi)
	}
	said, err := f.b.TakeFeedOption(ctx, fi, optionUnpin, "", "ana")
	if err != nil || !strings.Contains(said, "unpinned DEV-40") {
		t.Errorf("unpin = %q, %v; want DEV-40 unpinned", said, err)
	}
	if _, err := f.st.TicketPin(ctx, "DEV-40"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("pin after unpinning from the feed: %v; want none", err)
	}
}

// Home lists every pin with why its ticket waits, and the work board marks
// the pinned ticket with its machine.
func TestAPinShowsOnHomeAndTheWorkBoard(t *testing.T) {
	t.Parallel()
	f := pinnedFixture(t)
	ctx := context.Background()
	h, err := f.b.Home(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Pins) != 1 || h.Pins[0].Ticket != "DEV-40" || h.Pins[0].Machine != "ann-mbp" || h.Pins[0].Waits != pinnedWait {
		t.Errorf("Home pins = %+v; want DEV-40 on ann-mbp, waiting %q", h.Pins, pinnedWait)
	}
	work, err := f.b.Work(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var pin string
	for _, x := range work.Tickets {
		if x.Key == "DEV-40" {
			pin = x.Pin
		}
	}
	if pin != "ann-mbp" {
		t.Errorf("work ticket DEV-40 pin = %q; want ann-mbp", pin)
	}
}
