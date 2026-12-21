package store

import (
	"context"
	"errors"
	"testing"
)

// A repo's stack peak only grows: a later, smaller reading (a try cut short,
// a quiet ticket) does not lower what the capacity checks plan for.
func TestStackPeakKeepsTheLargest(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	if _, err := s.StackPeak(ctx, "acme/pipes"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no peak yet: err = %v, want ErrNotFound", err)
	}
	for _, n := range []int64{5 << 30, 3 << 30, 6 << 30} {
		if err := s.RecordStackPeak(ctx, "acme/pipes", n); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.StackPeak(ctx, "ACME/Pipes")
	if err != nil || got != 6<<30 {
		t.Errorf("StackPeak = %d, %v; want 6 GiB, the largest, whatever the repo's case", got, err)
	}
	if err := s.RecordStackPeak(ctx, "", 1); err == nil {
		t.Error("a peak with no repo was kept")
	}
}
