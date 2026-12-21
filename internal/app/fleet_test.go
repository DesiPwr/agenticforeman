package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// offlineWorker gives the fixture's server a watch over ann-mbp, which held
// DEV-31 and went silent past the timeout; DEV-31 then moved to the
// conductor.
func offlineWorker(t *testing.T, f *backendFixture) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	f.b.fleet = fleet.New(fleet.Config{Store: f.st, Now: func() time.Time { return now }})
	ann, err := f.st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", State: store.MachineApproved})
	if err != nil {
		t.Fatal(err)
	}
	l, err := f.st.GrantMachineLease(ctx, store.MachineLease{RunID: f.run.ID, Ticket: "DEV-31", MachineID: ann.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.fleet.CheckIn(ctx, workerproto.Heartbeat{Machine: "ann-mbp", Leases: []string{l.ID}}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(fleet.DefaultTimeout + time.Second)
	if err := f.b.fleet.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Subject: "DEV-31", Kind: scheduler.EventMoved,
		Body: `{"from":"ann-mbp","to":"conductor","why":"offline"}`}); err != nil {
		t.Fatal(err)
	}
}

// A worker offline is one Needs you item, named by the machine, saying
// since when and what happened to its work.
func TestAnOfflineWorkerIsOneItemInNeedsYou(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	offlineWorker(t, f)
	ctx := context.Background()
	inbox, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	var got []api.InboxItem
	for _, it := range inbox {
		if it.Kind == api.InboxMachineOffline {
			got = append(got, it)
		}
	}
	// One item per kind, its id the kind's whatever machines it
	// names; one machine's reads as it always did.
	if len(got) != 1 || !strings.HasPrefix(got[0].Text, "ann-mbp is offline") || got[0].Since == nil || !strings.Contains(got[0].Text, "DEV-31") {
		t.Fatalf("offline items = %+v; want one for ann-mbp, since when, naming DEV-31", got)
	}
	feed, err := f.b.Feed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(feed.Items, func(it api.FeedItem) bool { return it.ID == "machine_offline:workers" })
	if i < 0 {
		t.Fatalf("feed items = %+v; want machine_offline:workers", feed.Items)
	}
	if it := feed.Items[i]; !strings.Contains(it.Title, "ann-mbp is offline") || it.Why == "" || it.Since == nil {
		t.Errorf("feed item = %+v; want a title naming ann-mbp, why and since", it)
	}
}

// The presence list says where the work taken back went, from its
// ticket_moved event.
func TestThePresenceListSaysTheWorkMovedToTheConductor(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	offlineWorker(t, f)
	ps, err := fleetAPI(f.b.fleet, f.st).Presence(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || len(ps[0].Work) != 1 || ps[0].Work[0].Ticket != "DEV-31" || ps[0].Work[0].To != scheduler.Conductor {
		t.Errorf("presence = %+v; want DEV-31 moved to the conductor", ps)
	}
}

// A server with no watch has no machine presence items.
func TestNoWatchNoMachineItems(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	items, err := f.b.presenceItems(context.Background())
	if err != nil || len(items) != 0 {
		t.Errorf("presenceItems = %+v, %v; want none", items, err)
	}
}
