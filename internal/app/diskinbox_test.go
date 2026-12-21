package app

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The inbox says how much disk is free, and names each ticket that waits
// for disk space with why, so a person knows what to clear.
func TestInboxShowsFreeDiskAndTicketsWaitingForIt(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	sample, err := json.Marshal(resources.Sample{RunID: f.run.ID, Machine: resources.Machine{
		Disk: &disk.Space{HostFree: 90 * disk.GB, DockerFree: 12 * disk.GB, Docker: true}}})
	if err != nil {
		t.Fatal(err)
	}
	low := "low disk: 12 GB free in Docker, under 20 GB"
	capEv := func(key, kind, check, reason string) store.Event {
		b, _ := json.Marshal(map[string]string{"check": check, "reason": reason})
		return store.Event{RunID: f.run.ID, Kind: kind, Subject: key, Body: string(b)}
	}
	for _, ev := range []store.Event{
		{RunID: f.run.ID, Kind: resources.EventSampled, Subject: "run", Body: string(sample)},
		capEv("DEV-40", scheduler.EventCapacityWaiting, capacity.CheckDisk, low),
		capEv("DEV-41", scheduler.EventCapacityWaiting, capacity.CheckMemory, "free memory would be 100 MiB"),
		capEv("DEV-42", scheduler.EventCapacityWaiting, capacity.CheckDisk, low),
		capEv("DEV-42", scheduler.EventCapacityCleared, "", ""),
	} {
		if _, err := f.st.AppendEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	items, err := f.b.Inbox(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	want := []api.InboxItem{
		{Kind: api.InboxDisk, Subject: "disk", RunID: f.run.ID, Text: "Disk: 90 GB free on the host, over the 20 GB limit; 12 GB free in Docker, under the 20 GB limit"},
		{Kind: api.InboxLowDisk, Subject: "DEV-40", RunID: f.run.ID, Ticket: "DEV-40", Reason: low, Text: "waits: " + low},
	}
	for _, w := range want {
		if !slices.ContainsFunc(items, func(it api.InboxItem) bool { return reflect.DeepEqual(it, w) }) {
			t.Errorf("inbox has no %+v:\n%+v", w, items)
		}
	}
	for _, it := range items {
		if it.Kind == api.InboxLowDisk && it.Ticket != "DEV-40" {
			t.Errorf("inbox lists %s as waiting for disk: %+v", it.Ticket, it)
		}
	}
}

// The disk item is shown only when a disk is under its limit or a ticket
// waits for space, and says each disk's free space against its limit; a
// Docker that was not read is judged on the host alone.
func TestInboxDiskItemOnlyWhenLow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		space   disk.Space
		waiting bool
		pack    pack.Disk
		want    string
	}{
		{name: "plenty of space", space: disk.Space{HostFree: 466 * disk.GB, DockerFree: 50 * disk.GB, Docker: true}},
		{name: "Docker not read, host healthy", space: disk.Space{HostFree: 578 * disk.GB}},
		{name: "host low", space: disk.Space{HostFree: 12 * disk.GB, DockerFree: 50 * disk.GB, Docker: true},
			want: "Disk: 12 GB free on the host, under the 20 GB limit; 50 GB free in Docker, over the 20 GB limit"},
		{name: "host low, Docker not read", space: disk.Space{HostFree: 8 * disk.GB},
			want: "Disk: 8.0 GB free on the host, under the 20 GB limit; Docker not read"},
		{name: "Docker low", space: disk.Space{HostFree: 90 * disk.GB, DockerFree: 12 * disk.GB, Docker: true},
			want: "Disk: 90 GB free on the host, over the 20 GB limit; 12 GB free in Docker, under the 20 GB limit"},
		{name: "healthy, but a ticket waits", space: disk.Space{HostFree: 90 * disk.GB}, waiting: true,
			want: "Disk: 90 GB free on the host, over the 20 GB limit; Docker not read"},
		{name: "under the pack's own limit", space: disk.Space{HostFree: 90 * disk.GB}, pack: pack.Disk{HostMinGB: 100},
			want: "Disk: 90 GB free on the host, under the 100 GB limit; Docker not read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newBackendFixture(t)
			f.b.cfg.Pack.Disk = tc.pack
			recordDisk(t, f, tc.space, tc.waiting)
			got := diskTexts(t, f)
			var want []string
			if tc.want != "" {
				want = []string{tc.want}
			}
			if !slices.Equal(got, want) {
				t.Errorf("disk items = %q, want %q", got, want)
			}
		})
	}
}

// recordDisk records a resource sample reading space and, when waiting,
// a ticket that waits for disk space.
func recordDisk(t *testing.T, f *backendFixture, space disk.Space, waiting bool) {
	t.Helper()
	sample, err := json.Marshal(resources.Sample{RunID: f.run.ID, Machine: resources.Machine{Disk: &space}})
	if err != nil {
		t.Fatal(err)
	}
	evs := []store.Event{{RunID: f.run.ID, Kind: resources.EventSampled, Subject: "run", Body: string(sample)}}
	if waiting {
		b, _ := json.Marshal(map[string]string{"check": capacity.CheckDisk, "reason": "could not read free disk space"})
		evs = append(evs, store.Event{RunID: f.run.ID, Kind: scheduler.EventCapacityWaiting, Subject: "DEV-40", Body: string(b)})
	}
	for _, ev := range evs {
		if _, err := f.st.AppendEvent(context.Background(), ev); err != nil {
			t.Fatal(err)
		}
	}
}

// diskTexts are the texts of the run's inbox items of kind disk.
func diskTexts(t *testing.T, f *backendFixture) []string {
	t.Helper()
	items, err := f.b.Inbox(context.Background(), api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range items {
		if it.Kind == api.InboxDisk {
			got = append(got, it.Text)
		}
	}
	return got
}
