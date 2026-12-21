package capacity

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"
)

func TestParseMeminfo(t *testing.T) {
	const in = "MemTotal:       16314756 kB\nMemFree:          812344 kB\nMemAvailable:    9876543 kB\nBuffers:  1 kB\n"
	got, err := parseMeminfo(in)
	if err != nil || got != 9876543*1024 {
		t.Errorf("parseMeminfo = %d, %v; want %d", got, err, 9876543*1024)
	}
	if _, err := parseMeminfo("MemTotal: 1 kB\n"); err == nil {
		t.Error("parseMeminfo without MemAvailable: want an error")
	}
	if _, err := parseMeminfo("MemAvailable: lots kB\n"); err == nil {
		t.Error("parseMeminfo with a bad number: want an error")
	}
}

func TestParseVMStat(t *testing.T) {
	const in = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               10000.
Pages active:                            500000.
Pages inactive:                           20000.
Pages speculative:                         3000.
Pages throttled:                              0.
Pages wired down:                        200000.
Pages purgeable:                           4000.
`
	// Free, inactive, speculative and purgeable: what macOS hands a new
	// process without swapping, not free alone.
	got, err := parseVMStat(in)
	if want := int64(37000 * 16384); err != nil || got != want {
		t.Errorf("parseVMStat = %d, %v; want %d", got, err, want)
	}
	if _, err := parseVMStat("Pages free: 1.\n"); err == nil {
		t.Error("parseVMStat without a page size: want an error")
	}
	if _, err := parseVMStat("Mach Virtual Memory Statistics: (page size of 4096 bytes)\nPages active: 5.\n"); err == nil {
		t.Error("parseVMStat without free pages: want an error")
	}
}

func TestParseLoad(t *testing.T) {
	tests := []struct {
		in   string
		want float64
		bad  bool
	}{
		{in: "0.52 1.75 2.10 2/1093 12345\n", want: 1.75}, // /proc/loadavg
		{in: "{ 3.20 2.40 1.90 }\n", want: 2.40},          // sysctl -n vm.loadavg
		{in: "{ 3.20 }", bad: true},
		{in: "0.5 high 1", bad: true},
	}
	for _, tt := range tests {
		got, err := parseLoad(tt.in)
		if (err != nil) != tt.bad || (!tt.bad && got != tt.want) {
			t.Errorf("parseLoad(%q) = %v, %v; want %v (bad %v)", tt.in, got, err, tt.want, tt.bad)
		}
	}
}

// TestSystemReadsThisMachine takes a real reading where afm supports the
// OS, so the commands and files the probe relies on are seen to work.
func TestSystemReadsThisMachine(t *testing.T) {
	m, err := System{}.Read(context.Background())
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		if !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("Read on %s: err = %v, want ErrUnsupported", runtime.GOOS, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if m.FreeMemory <= 0 || m.Load < 0 {
		t.Errorf("Read = %+v, want free memory and a load average", m)
	}
	t.Logf("free memory %d MiB, 5-minute load %.2f, CPU idle %.0f%%", m.FreeMemory>>20, m.Load, m.CPUIdle)
}

// TestCPUMeterReadsThisMachine takes a real CPU reading where afm can read
// one: /proc/stat on Linux, host_statistics on macOS.
func TestCPUMeterReadsThisMachine(t *testing.T) {
	idle, err := (&CPUMeter{}).Idle(context.Background())
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		if !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("Idle on %s: err = %v, want ErrUnsupported", runtime.GOOS, err)
		}
		return
	}
	if errors.Is(err, errors.ErrUnsupported) {
		t.Skipf("not run: this build cannot read the CPU (%v)", err)
	}
	if err != nil || idle < 0 || idle > 100 {
		t.Fatalf("Idle = %v, %v; want a percent", idle, err)
	}
	t.Logf("CPU idle %.1f%%", idle)
}

func TestParseProcStat(t *testing.T) {
	const in = "cpu  100 5 50 800 40 3 2 0 7 0\ncpu0 1 1 1 1 1 1 1 1 0 0\nintr 1\n"
	got, err := parseProcStat(in)
	// Idle counts waiting on disk: a CPU waiting on disk is free for work.
	if want := (cpuTicks{idle: 840, total: 1000}); err != nil || got != want {
		t.Errorf("parseProcStat = %+v, %v; want %+v", got, err, want)
	}
	for _, bad := range []string{"intr 1\n", "cpu 1 2 3\n", "cpu 1 2 x 4 5 6 7 8\n"} {
		if _, err := parseProcStat(bad); err == nil {
			t.Errorf("parseProcStat(%q): want an error", bad)
		}
	}
}

// The meter measures idle over the time since its last reading, as the load
// average is smoothed, and over a short wait on its first.
func TestCPUMeterMeasuresSinceTheLastReading(t *testing.T) {
	samples := []cpuTicks{{idle: 100, total: 1000}, {idle: 150, total: 1100}, {idle: 230, total: 1200}, {idle: 230, total: 1200},
		{idle: 10, total: 50}, {idle: 40, total: 100}}
	i := 0
	m := &CPUMeter{read: func(context.Context) (cpuTicks, error) {
		s := samples[i]
		i++
		return s, nil
	}, settle: time.Millisecond}
	for _, want := range []float64{50, 80, 80, 80, 60} {
		got, err := m.Idle(context.Background())
		if err != nil || got != want {
			t.Fatalf("reading %d: Idle = %v, %v; want %v", i, got, err, want)
		}
	}
	failing := &CPUMeter{read: func(context.Context) (cpuTicks, error) { return cpuTicks{}, errors.New("boom") }}
	if _, err := failing.Idle(context.Background()); err == nil {
		t.Error("a failed read: want an error")
	}
}

// the CPU afm's own process used since the last reading counts as
// idle, so afm's own load does not hold back the builds it runs; the share
// it took is kept so a hold can say so.
func TestCPUMeterCountsAfmsOwnCPUAsIdle(t *testing.T) {
	// Each reading 10 s apart on 4 cores: 40 s of CPU in all.
	samples := []cpuTicks{{idle: 0, total: 0}, {idle: 100, total: 1000}, {idle: 200, total: 2000}, {idle: 1100, total: 3000}}
	owns := []time.Duration{0, 12 * time.Second, 12 * time.Second, 50 * time.Second}
	at := time.Unix(0, 0)
	i := 0
	m := &CPUMeter{read: func(context.Context) (cpuTicks, error) {
		s := samples[i]
		i++
		return s, nil
	}, own: func() (time.Duration, error) { return owns[i-1], nil },
		now:   func() time.Time { return at.Add(time.Duration(i) * 10 * time.Second) },
		cores: 4, settle: time.Millisecond}
	cases := []struct{ idle, own float64 }{
		{idle: 40, own: 30},  // 10% idle, afm used 12 s of 40 s
		{idle: 10, own: 0},   // afm used nothing
		{idle: 100, own: 95}, // 90% idle and afm's 38 s: no more than all of it
	}
	for n, c := range cases {
		got, err := m.Idle(context.Background())
		if err != nil || got != c.idle || m.Own() != c.own {
			t.Fatalf("reading %d: Idle = %v, %v, Own = %v; want %v and %v", n, got, err, m.Own(), c.idle, c.own)
		}
	}
	// afm's own CPU that cannot be read counts for nothing, and the machine's
	// idle stands.
	j := uint64(0)
	unread := &CPUMeter{read: func(context.Context) (cpuTicks, error) {
		j++
		return cpuTicks{idle: 50 * j, total: 100 * j}, nil
	}, own: func() (time.Duration, error) { return 0, errors.New("boom") }, settle: time.Millisecond}
	if got, err := unread.Idle(context.Background()); err != nil || got != 50 || unread.Own() != 0 {
		t.Errorf("own CPU unread: Idle = %v, %v, Own = %v; want 50 and 0", got, err, unread.Own())
	}
}

// A real reading of afm's own CPU time grows as it works.
func TestOwnCPUReadsThisProcess(t *testing.T) {
	before, err := ownCPU()
	if errors.Is(err, errors.ErrUnsupported) {
		t.Skipf("not run: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 50_000_000; n++ {
		_ = n * n
	}
	if after, err := ownCPU(); err != nil || after <= before {
		t.Fatalf("ownCPU = %v then %v, %v; want it to grow", before, after, err)
	}
}
