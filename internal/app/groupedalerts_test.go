package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Alerts from many workers are one Needs you item per kind,
// listing the machines, never one per machine per alert.
func TestManyWorkersAlertsAreGroupedByKind(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	for _, name := range []string{"w1", "w2", "w3"} {
		machineIn(t, f.st, name, store.MachineOnline, 2)
		low := calmReport(name, reportAt, 2)
		low.DiskFreeMB = 4000
		if name == "w2" {
			low.MemoryFreeMB = 100
		}
		report(t, f.b, low)
	}
	alerts := machineInbox(t, f.b, api.InboxMachineAlert)
	if len(alerts) != 2 {
		t.Fatalf("alerts = %+v; want one for disk and one for memory", alerts)
	}
	disk := alerts[0]
	if disk.Subject != "disk" || !strings.HasPrefix(disk.Text, "3 workers are low on disk: w1, w2, w3\n") {
		t.Errorf("disk alert = %q (%s); want one item naming all three", disk.Text, disk.Subject)
	}
	for _, name := range []string{"w1: free disk", "w2: free disk", "w3: free disk"} {
		if !strings.Contains(disk.Text, name) {
			t.Errorf("disk alert %q does not list %q", disk.Text, name)
		}
	}
	if mem := alerts[1]; mem.Subject != "memory" || !strings.HasPrefix(mem.Text, "w2: ") {
		t.Errorf("memory alert = %+v; want w2's alone, as one machine's reads", mem)
	}
	checkGroupedFeed(t, f.b)
}

// checkGroupedFeed checks b's feed holds the grouped disk and memory
// alerts, the disk one titled by the group's first line.
func checkGroupedFeed(t *testing.T, b *backend) {
	t.Helper()
	feed, err := b.Feed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range feed.Items {
		if it.ID == "machine_alert:disk" && it.Title != "3 workers are low on disk: w1, w2, w3" {
			t.Errorf("disk item title %q; want the group's first line", it.Title)
		}
	}
	if !hasFeedItem(feed, "machine_alert:disk") || !hasFeedItem(feed, "machine_alert:memory") {
		t.Errorf("feed lacks the grouped alerts: %+v", feed.Items)
	}
}

// Offline and paused machines are one item per kind too, each
// machine's why and work listed under it; one machine reads as before.
func TestPresenceNoticesAreGroupedByKind(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	items := presenceGroups([]fleet.Notice{
		{Kind: fleet.NoticeOffline, Machine: "w1", Since: at.Add(time.Minute), Why: "no check-in for 2 minutes", Tickets: []string{"DEV-1"}},
		{Kind: fleet.NoticeOffline, Machine: "w2", Since: at, Why: "no check-in for 3 minutes"},
		{Kind: fleet.NoticePaused, Machine: "w3", Since: at, Why: "its Docker does not answer"},
	})
	if len(items) != 2 {
		t.Fatalf("items = %+v; want one offline and one paused", items)
	}
	off := items[0]
	if off.Kind != api.InboxMachineOffline || !strings.HasPrefix(off.Text, "2 workers are offline: w1, w2\n") || !off.Since.Equal(at) {
		t.Errorf("offline item = %+v; want both named, since the earliest", off)
	}
	for _, s := range []string{"w1: no check-in for 2 minutes", "w1's tickets taken back to build elsewhere: DEV-1", "w2: no check-in for 3 minutes"} {
		if !strings.Contains(off.Text, s) {
			t.Errorf("offline item %q does not say %q", off.Text, s)
		}
	}
	if p := items[1]; p.Kind != api.InboxMachinePaused || !strings.HasPrefix(p.Text, "w3 is paused\nWhy: its Docker does not answer") {
		t.Errorf("paused item = %+v; want w3's as one machine's reads", p)
	}
	if api.FeedID(off) != "machine_offline:workers" {
		t.Errorf("offline id %q; want one id for the kind", api.FeedID(off))
	}
}
