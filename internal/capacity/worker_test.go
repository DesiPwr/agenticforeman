package capacity

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// workerLimits are a worker's limits: a 2 GiB floor, 1 GiB a stack, 512
// MiB Docker margin.
func workerLimits() Limits {
	return Limits{MemoryFloor: 2 * gib, SandboxMemory: gib, LoadCap: 8, MaxSandbox: 4, UsageMax: 0.8, WeeklyCap: 0.95,
		DockerMargin: gib / 2}
}

func TestAfford(t *testing.T) {
	t.Parallel()
	roomy := Figures{CPUs: 8, FreeMemory: 10 * gib, Load: 1, CPUIdle: 80, Busy: 1}
	for _, tt := range []struct {
		name string
		f    Figures
		want int
		by   string
	}{
		{name: "memory binds: one busy and eight more fit over the floor", f: roomy, want: 8, by: "cpu"},
		{name: "less free memory affords fewer", f: Figures{CPUs: 16, FreeMemory: 5 * gib, Busy: 1}, want: 4, by: "memory"},
		{name: "more free memory affords more", f: Figures{CPUs: 16, FreeMemory: 9 * gib, Busy: 1}, want: 8, by: "memory"},
		{name: "memory under the floor affords only the busy ones", f: Figures{CPUs: 16, FreeMemory: gib, Busy: 2}, want: 2, by: "memory"},
		{name: "Docker near its limit binds", f: Figures{CPUs: 16, FreeMemory: 20 * gib, Busy: 1,
			Docker: &DockerMemory{Total: 8 * gib, Used: 5 * gib}}, want: 3, by: "docker"},
		{name: "the owner's own load takes CPUs", f: Figures{CPUs: 8, FreeMemory: 20 * gib, OwnerCPU: 500}, want: 3, by: "cpu"},
		{name: "low disk affords only the busy ones", f: Figures{CPUs: 8, FreeMemory: 20 * gib, Busy: 1, DiskLow: "disk is low"}, want: 1, by: "disk"},
		{name: "plan usage at the cap affords only the busy ones", f: Figures{CPUs: 8, FreeMemory: 20 * gib, Usage: 0.8}, want: 0, by: "usage"},
		{name: "unknown memory is not counted", f: Figures{CPUs: 4, FreeMemory: Unknown}, want: 4, by: "cpu"},
		{name: "never under none", f: Figures{CPUs: 1, FreeMemory: 20 * gib, OwnerCPU: 400}, want: 0, by: "cpu"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := workerLimits().Afford(tt.f)
			if a.Total != tt.want || a.By != tt.by {
				t.Errorf("Afford = %+v; want %d by %s", a, tt.want, tt.by)
			}
			if a.Why == "" {
				t.Error("Afford says no why")
			}
		})
	}
}

// when the owner's own load on the machine rises, the worker
// takes fewer builders, and takes them back once it is quiet.
func TestOwnerLoadLowersSlotsAndQuietRestoresThem(t *testing.T) {
	t.Parallel()
	l := workerLimits()
	at := func(owner float64) int {
		return WorkerSlots(4, l.Afford(Figures{CPUs: 6, FreeMemory: 32 * gib, OwnerCPU: owner}).Total)
	}
	quiet, busy, quietAgain := at(20), at(350), at(20)
	if quiet != 4 || busy >= quiet || busy != 2 || quietAgain != quiet {
		t.Errorf("slots quiet %d, owner busy %d, quiet again %d; want 4, 2, 4", quiet, busy, quietAgain)
	}
}

func TestWorkerSlotsIsTheLowerOfApprovedAndAffordable(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ approved, affordable, want int }{{3, 5, 3}, {3, 1, 1}, {2, 2, 2}, {3, -1, 0}, {0, 4, 0}} {
		if got := WorkerSlots(tt.approved, tt.affordable); got != tt.want {
			t.Errorf("WorkerSlots(%d, %d) = %d; want %d", tt.approved, tt.affordable, got, tt.want)
		}
	}
}

// limits count per machine. With two workers approved for 2 and
// 3 slots and the conductor at 6 builders, 11 tickets build at once.
func TestTotalSlotsAddsEachMachine(t *testing.T) {
	t.Parallel()
	if got := TotalSlots(6, WorkerSlots(2, 5), WorkerSlots(3, 4)); got != 11 {
		t.Errorf("TotalSlots = %d; want 11", got)
	}
	if got := TotalSlots(6, WorkerSlots(2, 5)); got != 8 {
		t.Errorf("TotalSlots with one worker removed = %d; want 8", got)
	}
	if got := TotalSlots(6); got != 6 {
		t.Errorf("TotalSlots with no worker = %d; want the conductor's 6", got)
	}
}

func TestCheckFiguresRunsTheUsualChecks(t *testing.T) {
	t.Parallel()
	ok := Figures{CPUs: 8, FreeMemory: 10 * gib, Load: 1, CPUIdle: Unknown}
	for _, tt := range []struct {
		name  string
		f     Figures
		check string
	}{
		{name: "a calm worker passes", f: ok},
		{name: "low memory", f: Figures{CPUs: 8, FreeMemory: 2 * gib, Load: 1, CPUIdle: Unknown}, check: CheckMemory},
		{name: "busy CPU", f: Figures{CPUs: 8, FreeMemory: 10 * gib, Load: 9, CPUIdle: Unknown}, check: CheckLoad},
		{name: "low disk", f: Figures{CPUs: 8, FreeMemory: 10 * gib, Load: 1, CPUIdle: Unknown, DiskLow: "host disk has 1 GB free"}, check: CheckDisk},
		{name: "Docker full", f: Figures{CPUs: 8, FreeMemory: 10 * gib, CPUIdle: Unknown, Docker: &DockerMemory{Total: 4 * gib, Used: 4 * gib}}, check: CheckDocker},
		{name: "plan usage", f: Figures{CPUs: 8, FreeMemory: 10 * gib, CPUIdle: Unknown, Usage: 0.85}, check: CheckUsage},
		{name: "weekly cap stops", f: Figures{CPUs: 8, FreeMemory: 10 * gib, CPUIdle: Unknown, Usage: 0.5, Weekly: 0.96}, check: CheckWeekly},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			v := workerLimits().CheckFigures(tt.f, 0)
			if v.Check != tt.check {
				t.Errorf("CheckFigures = %+v; want check %q", v, tt.check)
			}
		})
	}
}

func report() *workerproto.Resources {
	return &workerproto.Resources{Machine: "ann-mbp", CPUs: 8, Load: 1, CPUIdle: 70, MemoryTotalMB: 16384, MemoryFreeMB: 8192,
		DiskFreeMB: 100_000, DockerDiskFreeMB: 60_000, DockerLimitMB: 8192, DockerUsedMB: 1024, OwnerCPUPercent: 50,
		Usage: 0.2, WeeklyUsage: 0.4, SlotsBusy: 1}
}

func TestFiguresFromAReport(t *testing.T) {
	t.Parallel()
	f := FiguresFrom(report(), disk.Limits{})
	want := Figures{CPUs: 8, FreeMemory: 8 * gib, Load: 1, CPUIdle: 70, OwnerCPU: 50, Docker: &DockerMemory{Total: 8 * gib, Used: gib},
		Usage: 0.2, Weekly: 0.4, Busy: 1}
	if f.CPUs != want.CPUs || f.FreeMemory != want.FreeMemory || f.Load != want.Load || f.CPUIdle != want.CPUIdle ||
		f.OwnerCPU != want.OwnerCPU || !reflect.DeepEqual(f.Docker, want.Docker) || f.Usage != want.Usage || f.Weekly != want.Weekly ||
		f.Busy != want.Busy || f.DiskLow != "" {
		t.Errorf("FiguresFrom = %+v; want %+v", f, want)
	}
	r := report()
	r.DockerLimitMB, r.DockerUsedMB, r.DiskFreeMB = 0, 0, 1000
	f = FiguresFrom(r, disk.Limits{})
	if f.Docker != nil || f.DiskLow == "" {
		t.Errorf("FiguresFrom with no Docker and little disk = %+v; want no Docker and the disk low", f)
	}
}

// low disk, low memory or Docker near its limit each raise an
// alert naming the machine, the figure and its limit.
func TestAlerts(t *testing.T) {
	t.Parallel()
	if a := workerLimits().Alerts(report(), disk.Limits{}); len(a) != 0 {
		t.Fatalf("a healthy machine raised %+v", a)
	}
	r := report()
	r.DiskFreeMB, r.MemoryFreeMB, r.DockerUsedMB = 5000, 1024, 7900
	got := workerLimits().Alerts(r, disk.Limits{})
	figures := make([]string, 0, len(got))
	for _, a := range got {
		figures = append(figures, a.Figure)
		if !strings.Contains(a.Text, "ann-mbp") || !strings.Contains(a.Text, "limit") {
			t.Errorf("alert %q does not name the machine and its limit", a.Text)
		}
		if a.Value >= a.Limit {
			t.Errorf("alert %+v: value not under its limit", a)
		}
	}
	if strings.Join(figures, ",") != "disk,memory,docker" {
		t.Errorf("alerts for %v; want disk, memory, docker", figures)
	}
}

func TestSuggestSlots(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	series := func(start time.Duration, values ...int) []SlotPoint {
		out := make([]SlotPoint, 0, len(values))
		step := -start / time.Duration(max(len(values)-1, 1))
		for i, v := range values {
			out = append(out, SlotPoint{At: now.Add(start + time.Duration(i)*step), Affordable: v})
		}
		return out
	}
	for _, tt := range []struct {
		name   string
		points []SlotPoint
		ok     bool
		to     int
	}{
		{name: "a day above approval suggests raising to the least seen", points: series(-25*time.Hour, 5, 6, 5, 7), ok: true, to: 5},
		{name: "a day below approval suggests lowering to the most seen", points: series(-25*time.Hour, 1, 2, 1), ok: true, to: 2},
		{name: "less than a day is not enough", points: series(-20*time.Hour, 5, 6, 5)},
		{name: "a dip to approval breaks it", points: series(-25*time.Hour, 5, 3, 5)},
		{name: "above then below is no suggestion", points: series(-25*time.Hour, 5, 1)},
		{name: "no points", points: nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, ok := SuggestSlots(tt.points, 3, now, SuggestWindow)
			if ok != tt.ok || (ok && (s.To != tt.to || s.From != 3 || s.Why == "")) {
				t.Errorf("SuggestSlots = %+v, %v; want %v to %d", s, ok, tt.ok, tt.to)
			}
		})
	}
}
