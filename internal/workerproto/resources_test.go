package workerproto

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func fullResources() *Resources {
	return &Resources{
		Machine: "ann-mbp", At: at, OS: "darwin", CPUs: 8, Load: 2.5, CPUIdle: 61, MemoryTotalMB: 16384, MemoryFreeMB: 6144,
		DiskFreeMB: 90000, DockerDiskFreeMB: 40000, DockerLimitMB: 8192, DockerUsedMB: 2048,
		Agents: []Share{{Name: "builder-1", CPUPercent: 40, MemoryMB: 300}},
		Stacks: []Share{{Name: "DEV-1", CPUPercent: 80, MemoryMB: 900}},
		Checks: []CheckMemory{{Lease: "k3v9q2xa", MemoryMB: 700}},
		Power:  PowerBattery, BatteryPercent: 64, WokeAt: at.Add(-10 * time.Minute),
		OwnerCPUPercent: 120, Usage: 0.3, WeeklyUsage: 0.5, SlotsBusy: 1, RoundTripMS: 14, Affordable: 4,
	}
}

// the resources message round-trips with every field.
func TestResourcesRoundTrips(t *testing.T) {
	t.Parallel()
	roundTrip(t, fullResources())
	if Versions[KindResources] != 1 {
		t.Errorf("resources is at version %d; want 1", Versions[KindResources])
	}
}

// a report from a worker older than the platform and checks fields still
// reads, its platform and its checks unknown.
func TestResourcesFromAnOlderWorkerDecode(t *testing.T) {
	t.Parallel()
	r := fullResources()
	r.OS, r.Checks = "", nil
	raw, err := Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"os"`) || strings.Contains(string(raw), `"checks"`) {
		t.Fatalf("encoded %s; want no os or checks field, as an older worker sends", raw)
	}
	m, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := m.(*Resources); !ok || got.OS != "" || got.Checks != nil || got.CPUs != 8 {
		t.Errorf("decoded %+v; want the report with no platform or checks", m)
	}
}

// a worker sends resources in place of figures, and the figures
// it holds are the same, field for field.
func TestFiguresOfResources(t *testing.T) {
	t.Parallel()
	want := Figures{Machine: "ann-mbp", At: at, SlotsBusy: 1, Load: 2.5, MemoryFreeMB: 6144, DiskFreeMB: 90000, Usage: 0.3, RoundTripMS: 14}
	if got := FiguresOf(fullResources()); got != want {
		t.Errorf("FiguresOf = %+v; want %+v", got, want)
	}
}

// the figures message is checked against a fixed schema. Its JSON
// carries exactly the fields below, and an extra one, such as a file name
// or a program, is refused.
func TestResourcesSchemaIsFixed(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(fullResources())
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	want := []string{"affordable", "agents", "at", "battery_percent", "checks", "cpu_idle", "cpus", "disk_free_mb", "docker_disk_free_mb",
		"docker_limit_mb", "docker_used_mb", "load", "machine", "memory_free_mb", "memory_total_mb", "os", "owner_cpu_percent",
		"power", "round_trip_ms", "slots_busy", "stacks", "usage", "weekly_usage", "woke_at"}
	got := make([]string, 0, len(fields))
	for k := range fields {
		got = append(got, k)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("fields = %v; want exactly %v", got, want)
	}
	for _, extra := range []string{`"processes":["Safari"]`, `"files":["/Users/ann/secret.txt"]`} {
		body := strings.TrimSuffix(string(raw), "}") + "," + extra + "}"
		env := `{"kind":"resources","version":1,"body":` + body + `}`
		if m, err := Decode([]byte(env)); err == nil {
			t.Errorf("Decode with %s = %+v; want refused", extra, m)
		}
	}
	share := `{"kind":"resources","version":1,"body":{"machine":"m","agents":[{"name":"b","cpu_percent":1,"memory_mb":1,"cmdline":"x"}]}}`
	if _, err := Decode([]byte(share)); err == nil {
		t.Error("a share with an extra field decoded; want refused")
	}
}
