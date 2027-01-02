package store

import (
	"context"
	"errors"
	"math"
	"testing"
)

// An in-stack check's measured CPU and memory are kept per project and
// check name beside the stack peaks, a heavier run raising each figure at
// once, so the check queue plans for it.
func TestCheckUsageKeepsTheLargestPerRepoAndCheck(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	if _, err := s.CheckUsage(ctx, "acme/pipes", "make test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no usage yet: err = %v, want ErrNotFound", err)
	}
	for _, u := range []CheckUsage{
		{CoresAvg: 2.5, CoresPeak: 4, MemoryPeak: 3 << 30},
		{CoresAvg: 3, CoresPeak: 3.5, MemoryPeak: 2 << 30},
	} {
		if err := s.RecordCheckUsage(ctx, "acme/pipes", "make test", u); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RecordCheckUsage(ctx, "acme/pipes", "make lint", CheckUsage{CoresAvg: 1, CoresPeak: 1, MemoryPeak: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	got, err := s.CheckUsage(ctx, "ACME/Pipes", "make test")
	if err != nil {
		t.Fatal(err)
	}
	if got.CoresAvg != 3 || got.CoresPeak != 4 || got.MemoryPeak != 3<<30 || got.MeasuredAt.IsZero() {
		t.Errorf("CheckUsage = %+v; want the largest of each figure, 3 cores average, 4 at peak, 3 GiB", got)
	}
	lint, err := s.CheckUsage(ctx, "acme/pipes", "make lint")
	if err != nil || lint.CoresAvg != 1 {
		t.Errorf("make lint = %+v, %v; want its own figures", lint, err)
	}
	if err := s.RecordCheckUsage(ctx, "", "make test", CheckUsage{}); err == nil {
		t.Error("usage with no repo was kept")
	}
	if err := s.RecordCheckUsage(ctx, "acme/pipes", " ", CheckUsage{}); err == nil {
		t.Error("usage with no check name was kept")
	}
}

// One heavy run does not set a check's cores for good: its average comes down
// over the quieter runs after it, while the memory peak stays, as too little
// memory kills a check where too few cores only slow it.
func TestCheckUsageCoresComeDownOverQuieterRuns(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	record := func(u CheckUsage) CheckUsage {
		t.Helper()
		if err := s.RecordCheckUsage(ctx, "acme/pipes", "one test", u); err != nil {
			t.Fatal(err)
		}
		got, err := s.CheckUsage(ctx, "acme/pipes", "one test")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	quiet := CheckUsage{CoresAvg: 1, CoresPeak: 2, MemoryPeak: 1 << 30}
	record(CheckUsage{CoresAvg: 6, CoresPeak: 8, MemoryPeak: 8 << 30})
	if got := record(quiet); math.Abs(got.CoresAvg-5) > 1e-9 {
		t.Errorf("after one quiet run = %v cores; want 5, a fifth of the way down", got.CoresAvg)
	}
	if got := record(CheckUsage{MemoryPeak: 1 << 30}); math.Abs(got.CoresAvg-5) > 1e-9 {
		t.Errorf("after a run whose cores were not read = %v cores; want 5 still", got.CoresAvg)
	}
	var got CheckUsage
	for range 15 {
		got = record(quiet)
	}
	if got.CoresAvg < 1 || got.CoresAvg > 1.2 {
		t.Errorf("after many quiet runs = %v cores; want about 1", got.CoresAvg)
	}
	if got.CoresPeak != 8 || got.MemoryPeak != 8<<30 {
		t.Errorf("peaks = %v cores, %d bytes; want the largest kept", got.CoresPeak, got.MemoryPeak)
	}
	if got := record(CheckUsage{CoresAvg: 4}); got.CoresAvg != 4 {
		t.Errorf("after a heavier run = %v cores; want 4 at once", got.CoresAvg)
	}
}
