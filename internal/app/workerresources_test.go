package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

var reportAt = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

// machineIn keeps a machine in state with approved slots.
func machineIn(t *testing.T, st *store.Store, name, state string, approved int) store.Machine {
	t.Helper()
	m, err := st.CreateMachine(context.Background(), store.Machine{Name: name, Owner: "ann", State: state, SlotsOffered: approved,
		SlotsAllowed: approved, Servers: []string{store.AllServers}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// calmReport is a healthy worker's report: room to spare everywhere.
func calmReport(name string, at time.Time, affordable int) *workerproto.Resources {
	return &workerproto.Resources{Machine: name, At: at, CPUs: 8, Load: 1, CPUIdle: 80, MemoryTotalMB: 32768, MemoryFreeMB: 16384,
		DiskFreeMB: 200_000, DockerDiskFreeMB: 100_000, DockerLimitMB: 16384, DockerUsedMB: 2048, Agents: []workerproto.Share{},
		Stacks: []workerproto.Share{}, Power: workerproto.PowerMains, BatteryPercent: -1, Usage: 0.2, WeeklyUsage: 0.3,
		RoundTripMS: 15, Affordable: affordable}
}

func report(t *testing.T, b *backend, r *workerproto.Resources) {
	t.Helper()
	if err := b.ReportResources(context.Background(), r.Machine, r); err != nil {
		t.Fatalf("ReportResources: %v", err)
	}
}

func workerRow(t *testing.T, b *backend, name string) api.WorkerResources {
	t.Helper()
	rows, err := b.WorkerResources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no row for %s in %+v", name, rows)
	return api.WorkerResources{}
}

// A worker's report is kept as its figure history, the one
// source, with the whole report beside it, and shown in its panel.
func TestAReportIsKeptAsTheMachinesFigures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	m := machineIn(t, f.st, "ann-mbp", store.MachineOnline, 3)
	r := calmReport("ann-mbp", time.Now().UTC().Add(-time.Minute), 5)
	report(t, f.b, r)
	figures, err := f.st.ListMachineFigures(ctx, m.ID, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	want := workerproto.FiguresOf(r)
	if len(figures) != 1 || figures[0].MemoryFreeMB != want.MemoryFreeMB || figures[0].RoundTripMS != 15 || figures[0].Usage != 0.2 {
		t.Fatalf("figures = %+v; want the report's", figures)
	}
	h, err := f.b.WorkerHistory(ctx, "ann-mbp", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if h.Approved != 3 || len(h.Figures) != 1 || len(h.Extras) != 1 || h.Extras[0].DockerLimitMB != 16384 {
		t.Errorf("history = %+v; want the figures and the report", h)
	}
	if _, err := f.b.WorkerHistory(ctx, "ghost", time.Hour); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("history of an unknown machine: err = %v; want not found", err)
	}
}

// Only a machine a person approved reports; an unknown one is a miss.
func TestAReportFromAMachineNotApprovedIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	for _, state := range []string{store.MachineAsked, store.MachineDeclined, store.MachineRemoved} {
		machineIn(t, f.st, state, state, 1)
		if err := f.b.ReportResources(ctx, state, calmReport(state, reportAt, 1)); !errors.Is(err, api.ErrConflict) {
			t.Errorf("a report from a machine %s: err = %v; want a conflict", state, err)
		}
	}
	if err := f.b.ReportResources(ctx, "ghost", calmReport("ghost", reportAt, 1)); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("a report from an unknown machine: err = %v; want not found", err)
	}
}

// A worker whose affordable number rises gets no more work than
// approved; one whose number falls gets fewer. The row shows both.
func TestAWorkerIsHandedTheLowerOfApprovedAndAffordable(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	machineIn(t, f.st, "ann-mbp", store.MachineOnline, 3)
	report(t, f.b, calmReport("ann-mbp", reportAt, 5))
	if row := workerRow(t, f.b, "ann-mbp"); row.Approved != 3 || row.Affordable != 5 || row.Slots != 3 || row.Latest == nil {
		t.Errorf("row with room = %+v; want approved 3, affordable 5, slots 3", row)
	}
	report(t, f.b, calmReport("ann-mbp", reportAt.Add(30*time.Second), 1))
	if row := workerRow(t, f.b, "ann-mbp"); row.Affordable != 1 || row.Slots != 1 {
		t.Errorf("row with little room = %+v; want affordable 1, slots 1", row)
	}
}

// The usual capacity checks run on a worker's figures; a low or
// busy worker is held, so it gets no work.
func TestALowOrBusyWorkerIsHeld(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	machineIn(t, f.st, "low", store.MachineOnline, 3)
	machineIn(t, f.st, "busy", store.MachineOnline, 3)
	low := calmReport("low", reportAt, 3)
	low.MemoryFreeMB = 512
	report(t, f.b, low)
	busy := calmReport("busy", reportAt, 3)
	busy.Load, busy.CPUIdle = 12, -1
	report(t, f.b, busy)
	if row := workerRow(t, f.b, "low"); !strings.Contains(row.Held, "free memory") {
		t.Errorf("low worker held %q; want free memory", row.Held)
	}
	if row := workerRow(t, f.b, "busy"); !strings.Contains(row.Held, "load average") {
		t.Errorf("busy worker held %q; want the load", row.Held)
	}
}

// A worker is held by its own platform, whatever the conductor's: a macOS
// one by the CPU idle floor, as a macOS conductor is, a Linux one by the
// load cap, and one whose report names no platform (an older afm's) by the
// load cap too. Its row and placement agree.
func TestAWorkerIsHeldByItsOwnPlatform(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, goos string
		load, idle float64
		held       string // "" takes work
	}{
		{"macOS, high load and idle CPU", "darwin", 17, 84, ""},
		{"macOS, idle at the floor", "darwin", 17, capacity.DefaultDarwinIdleFloor, ""},
		{"macOS, low load and busy CPU", "darwin", 1, 10, "CPU idle 10% is under the floor of 25%"},
		{"macOS, CPU idle not read", "darwin", 17, capacity.Unknown, "load average 17.00 is at or over the cap of 8.00"},
		{"Linux, high load and idle CPU", "linux", 17, 84, "load average 17.00 is at or over the cap of 8.00"},
		{"Linux, low load and busy CPU", "linux", 1, 10, ""},
		{"no platform, high load and idle CPU", "", 17, 84, "load average 17.00 is at or over the cap of 8.00"},
		{"no platform, low load and busy CPU", "", 1, 10, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newBackendFixture(t)
			m := machineIn(t, f.st, "ann-mbp", store.MachineOnline, 3)
			r := calmReport("ann-mbp", reportAt, 3)
			r.OS, r.Load, r.CPUIdle = tt.goos, tt.load, tt.idle
			report(t, f.b, r)
			row := workerRow(t, f.b, "ann-mbp")
			if (tt.held == "") != (row.Held == "") || !strings.Contains(row.Held, tt.held) {
				t.Errorf("row held %q; want %q", row.Held, tt.held)
			}
			if c := workerCandidate(m, row.Latest, "acme/api", reportAt); c.Held != row.Held || c.FreeSlots != 3 {
				t.Errorf("candidate held %q with %d free slots; want %q, as its row, and 3", c.Held, c.FreeSlots, row.Held)
			}
		})
	}
}

// machineInbox is the inbox's items of kind.
func machineInbox(t *testing.T, b *backend, kind string) []api.InboxItem {
	t.Helper()
	items, err := b.machineItems(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []api.InboxItem
	for _, it := range items {
		if it.Kind == kind {
			out = append(out, it)
		}
	}
	return out
}

// Low disk raises one Needs you item naming the machine, the
// figure and its limit; it is not raised again while still low, and it
// clears itself on recovery.
func TestALowDiskAlertIsRaisedOnceAndClears(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	machineIn(t, f.st, "ann-mbp", store.MachineOnline, 3)
	low := calmReport("ann-mbp", reportAt, 3)
	low.DiskFreeMB = 4000
	report(t, f.b, low)
	low.At = low.At.Add(30 * time.Second)
	report(t, f.b, low)
	alerts := machineInbox(t, f.b, api.InboxMachineAlert)
	if len(alerts) != 1 {
		t.Fatalf("alerts = %+v; want one", alerts)
	}
	for _, s := range []string{"ann-mbp", "free disk", "limit"} {
		if !strings.Contains(alerts[0].Text, s) {
			t.Errorf("alert %q does not say %q", alerts[0].Text, s)
		}
	}
	feed, err := f.b.Feed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// One item per figure, however many workers are low on it.
	if !hasFeedItem(feed, "machine_alert:disk") {
		t.Errorf("feed has no machine_alert:disk: %+v", feed.Items)
	}
	report(t, f.b, calmReport("ann-mbp", reportAt.Add(time.Minute), 3))
	if alerts := machineInbox(t, f.b, api.InboxMachineAlert); len(alerts) != 0 {
		t.Errorf("alerts after recovery = %+v; want none", alerts)
	}
}

func hasFeedItem(f api.Feed, id string) bool {
	for _, it := range f.Items {
		if it.ID == id {
			return true
		}
	}
	return false
}

// A day above approval raises one suggestion, not repeated while
// unanswered, and accepted in one click; afm never changes an approval on
// its own.
func TestADayAboveApprovalSuggestsRaisingIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	m := machineIn(t, f.st, "ann-mbp", store.MachineOnline, 3)
	for at := reportAt; !at.After(reportAt.Add(23 * time.Hour)); at = at.Add(time.Hour) {
		report(t, f.b, calmReport("ann-mbp", at, 5))
	}
	if got := machineInbox(t, f.b, api.InboxMachineSlots); len(got) != 0 {
		t.Fatalf("suggested %+v before a day passed", got)
	}
	for _, at := range []time.Time{reportAt.Add(24 * time.Hour), reportAt.Add(25 * time.Hour), reportAt.Add(26 * time.Hour)} {
		report(t, f.b, calmReport("ann-mbp", at, 6))
	}
	got := machineInbox(t, f.b, api.InboxMachineSlots)
	if len(got) != 1 || !strings.Contains(got[0].Text, "from 3 to 5") {
		t.Fatalf("suggestions = %+v; want one, from 3 to 5", got)
	}
	if still, _ := f.st.MachineByName(ctx, "ann-mbp"); still.SlotsAllowed != 3 {
		t.Fatalf("approval changed to %d on its own", still.SlotsAllowed)
	}
	item := feedItem(t, f.b, "machine_slots:ann-mbp")
	if len(item.Options) != 2 || item.Options[0].ID != "accept" || !item.Options[0].Recommended {
		t.Fatalf("feed item = %+v; want accept and dismiss", item)
	}
	if _, err := f.b.TakeFeedOption(ctx, item, "accept", "", "naresh"); err != nil {
		t.Fatal(err)
	}
	after, err := f.st.GetMachine(ctx, m.ID)
	if err != nil || after.SlotsAllowed != 5 {
		t.Fatalf("approved after accepting = %d, %v; want 5", after.SlotsAllowed, err)
	}
	hist, err := f.st.ListMachineHistory(ctx, m.ID)
	if err != nil || len(hist) == 0 || hist[len(hist)-1].By != "naresh" || !strings.Contains(hist[len(hist)-1].Detail, "5") {
		t.Errorf("history = %+v, %v; want naresh's change recorded", hist, err)
	}
	if got := machineInbox(t, f.b, api.InboxMachineSlots); len(got) != 0 {
		t.Errorf("suggestions after accepting = %+v; want none", got)
	}
}

// feedItem is the feed's item with id, or a zero item when there is none.
func feedItem(t *testing.T, b *backend, id string) api.FeedItem {
	t.Helper()
	feed, err := b.Feed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range feed.Items {
		if it.ID == id {
			return it
		}
	}
	return api.FeedItem{}
}

func TestDismissingASlotSuggestionLeavesTheApproval(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	m := machineIn(t, f.st, "ann-mbp", store.MachineOnline, 3)
	// Reports on the store's own clock, an hour apart, up to now: the
	// dismissal is answered now, between two of them.
	start := time.Now().Add(-25 * time.Hour)
	for at := start; !at.After(start.Add(25 * time.Hour)); at = at.Add(time.Hour) {
		report(t, f.b, calmReport("ann-mbp", at, 1))
	}
	got := machineInbox(t, f.b, api.InboxMachineSlots)
	if len(got) != 1 || !strings.Contains(got[0].Text, "from 3 to 1") {
		t.Fatalf("suggestions = %+v; want lowering from 3 to 1", got)
	}
	if _, err := f.b.TakeFeedOption(ctx, api.FeedItem{ID: api.FeedID(got[0]), Kind: api.InboxMachineSlots}, "dismiss", "", "naresh"); err != nil {
		t.Fatal(err)
	}
	if after, _ := f.st.GetMachine(ctx, m.ID); after.SlotsAllowed != 3 {
		t.Errorf("approved after dismissing = %d; want 3", after.SlotsAllowed)
	}
	// The dismissal holds: the reports that go on, still below, raise
	// nothing until a fresh day of them has passed since it.
	next := start.Add(26 * time.Hour)
	for ; next.Before(start.Add(48 * time.Hour)); next = next.Add(time.Hour) {
		report(t, f.b, calmReport("ann-mbp", next, 1))
		if got := machineInbox(t, f.b, api.InboxMachineSlots); len(got) != 0 {
			t.Fatalf("suggestions at %s, within a day of the dismissal = %+v; want none", next.Sub(start), got)
		}
	}
	for ; !next.After(start.Add(52 * time.Hour)); next = next.Add(time.Hour) {
		report(t, f.b, calmReport("ann-mbp", next, 1))
	}
	if got := machineInbox(t, f.b, api.InboxMachineSlots); len(got) != 1 || !strings.Contains(got[0].Text, "from 3 to 1") {
		t.Errorf("suggestions a full day after the dismissal = %+v; want it raised again, the figures still below", got)
	}
}

// Limits count per machine. With two workers approved for 2 and 3
// slots and the conductor at 6 builders, 11 tickets build at once, and the
// plan's expected peak says so; removing a worker lowers it.
func TestThePlansPeakCountsOnlineWorkers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	if _, err := f.st.CreateProject(ctx, store.Project{Name: "afm", Options: `{"Builders": 6, "MaxAgents": 12}`}); err != nil {
		t.Fatal(err)
	}
	var tickets []plan.Ticket
	for i := range 12 {
		tickets = append(tickets, plan.Ticket{Key: fmt.Sprintf("DEV-%d", 100+i)})
	}
	r := plannedRun(t, f.st, "Wide", tickets...)
	if err := f.st.SetPlanStart(ctx, store.PlanStart{RunID: r.ID, Options: `{"ProjectName": "afm"}`}); err != nil {
		t.Fatal(err)
	}
	peak := func() (int, int) {
		v, err := f.b.RunPlan(ctx, api.RunRef(r.ID))
		if err != nil {
			t.Fatal(err)
		}
		return v.Parallelism.Builders, v.Parallelism.Peak
	}
	if b, p := peak(); b != 6 || p != 6 {
		t.Fatalf("with no worker: builders %d, peak %d; want 6, 6", b, p)
	}
	two := machineIn(t, f.st, "two", store.MachineOnline, 2)
	machineIn(t, f.st, "three", store.MachineOnline, 3)
	machineIn(t, f.st, "asleep", store.MachineOffline, 4)
	report(t, f.b, calmReport("two", reportAt, 5))
	report(t, f.b, calmReport("three", reportAt, 4))
	report(t, f.b, calmReport("asleep", reportAt, 4))
	if b, p := peak(); b != 11 || p != 11 {
		t.Errorf("with workers of 2 and 3: builders %d, peak %d; want 11, 11", b, p)
	}
	two.State = store.MachineRemoved
	if err := f.st.UpdateMachine(ctx, two); err != nil {
		t.Fatal(err)
	}
	if b, p := peak(); b != 9 || p != 9 {
		t.Errorf("with the worker of 2 removed: builders %d, peak %d; want 9, 9", b, p)
	}
}

// The peak afm plan prints before approval counts the online
// workers serving this server, as the plan view does: a worker of 2 serving
// every server adds 2 to the builders, one serving only another server adds
// none.
func TestAfmPlanPrintsAPeakCountingWorkersServingThisServer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	f.b.cfg.ServerName = "team"
	savedPlan(t, f.st, false)
	before := printedBuilders(t, f)
	for _, m := range []struct {
		name    string
		servers []string
	}{{"all", []string{store.AllServers}}, {"elsewhere", []string{"other"}}} {
		if _, err := f.st.CreateMachine(ctx, store.Machine{Name: m.name, Owner: "ann", State: store.MachineOnline,
			SlotsOffered: 2, SlotsAllowed: 2, Servers: m.servers}); err != nil {
			t.Fatal(err)
		}
		report(t, f.b, calmReport(m.name, reportAt, 8))
	}
	if got := printedBuilders(t, f); got != before+2 {
		t.Errorf("afm plan prints a peak of %d builders with the worker; want %d, the conductor's %d and the 2 serving team", got, before+2, before)
	}
}

// printedBuilders is the "of N" builders afm plan --show prints.
func printedBuilders(t *testing.T, f *backendFixture) int {
	t.Helper()
	res, err := f.b.Plan(context.Background(), cli.PlanOptions{Mode: cli.PlanShow, Project: "Billing", GitHubRepo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`expected peak of builders running: \d+ of (\d+)`).FindStringSubmatch(res.Text)
	if m == nil {
		t.Fatalf("no peak of builders in:\n%s", res.Text)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Only the online workers serving this server count
// toward its plans' peak, as machines read it: one serving none takes no
// work, "*" serves every server, and a named list serves those named. A
// server started without a name is known to workers as unnamedServer.
func TestOnlyWorkersServingThisServerCountTowardItsSlots(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tt := range []struct {
		name, server string
		want         int
	}{
		{"unnamed", "", 2 + 3},
		{"team", "team", 2 + 5},
		{"other", "other", 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newBackendFixture(t)
			f.b.cfg.ServerName = tt.server
			for _, m := range []struct {
				name    string
				slots   int
				servers []string
			}{
				{"all", 2, []string{store.AllServers}},
				{"none", 4, []string{}},
				{"default-only", 3, []string{unnamedServer}},
				{"team-only", 5, []string{"team"}},
			} {
				if _, err := f.st.CreateMachine(ctx, store.Machine{Name: m.name, Owner: "ann", State: store.MachineOnline,
					SlotsOffered: m.slots, SlotsAllowed: m.slots, Servers: m.servers}); err != nil {
					t.Fatal(err)
				}
				report(t, f.b, calmReport(m.name, reportAt, 8))
			}
			got, err := f.b.onlineWorkerSlots(ctx, f.b.workerServer())
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("slots serving %q = %d; want %d", tt.server, got, tt.want)
			}
		})
	}
}

// A machine's latest report says when there is none
// rather than answering a miss with nothing at all.
func TestLatestReportSaysWhenThereIsNone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	m := machineIn(t, f.st, "ann-mbp", store.MachineOnline, 3)
	if r, ok, err := latestReport(ctx, f.st, m); err != nil || ok || r != nil {
		t.Errorf("before any report: %+v, %v, %v; want none, false, no error", r, ok, err)
	}
	report(t, f.b, calmReport("ann-mbp", reportAt, 3))
	if r, ok, err := latestReport(ctx, f.st, m); err != nil || !ok || r == nil || r.Machine != "ann-mbp" {
		t.Errorf("after a report: %+v, %v, %v; want it, true, no error", r, ok, err)
	}
}

// A removed machine can no longer report, so its alert
// would never clear and its slot suggestion would rewrite a machine that
// is gone. Neither shows in Needs you, and its suggestion cannot be taken.
func TestARemovedMachinesAlertsAndSuggestionsLeaveNeedsYou(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	m := machineIn(t, f.st, "ann-mbp", store.MachineOnline, 3)
	low := calmReport("ann-mbp", reportAt, 3)
	low.DiskFreeMB = 4000
	report(t, f.b, low)
	if _, _, err := f.st.RaiseMachineSuggestion(ctx, store.MachineSuggestion{MachineID: m.ID, From: 3, To: 5, Why: "it afforded 5 all day"}); err != nil {
		t.Fatal(err)
	}
	if a, s := machineInbox(t, f.b, api.InboxMachineAlert), machineInbox(t, f.b, api.InboxMachineSlots); len(a) != 1 || len(s) != 1 {
		t.Fatalf("before removal: alerts %+v, suggestions %+v; want one of each", a, s)
	}
	m.State = store.MachineRemoved
	if err := f.st.UpdateMachine(ctx, m); err != nil {
		t.Fatal(err)
	}
	if items, err := f.b.machineItems(ctx); err != nil || len(items) != 0 {
		t.Errorf("after removal: items %+v, %v; want none", items, err)
	}
	item := api.FeedItem{ID: api.InboxMachineSlots + ":ann-mbp", Kind: api.InboxMachineSlots}
	if _, err := f.b.TakeFeedOption(ctx, item, "accept", "", "naresh"); err == nil {
		t.Error("accepted a removed machine's suggestion; want it refused")
	}
	if after, _ := f.st.GetMachine(ctx, m.ID); after.SlotsAllowed != 3 {
		t.Errorf("a removed machine's slots became %d; want 3, untouched", after.SlotsAllowed)
	}
}
