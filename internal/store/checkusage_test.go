package store

import (
	"context"
	"errors"
	"testing"
)

// An in-stack check's measured CPU and memory are kept per project and
// check name beside the stack peaks, each figure the largest seen, so the
// check queue plans for the heaviest run.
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
