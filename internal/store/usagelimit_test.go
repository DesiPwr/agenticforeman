package store

import (
	"context"
	"testing"
)

// The plan usage limit is one server setting, 80% until set, kept
// from just above 0 to 1.
func TestTheUsageLimitIsAServerSetting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	if v, err := s.UsageLimit(ctx); err != nil || v != DefaultUsageLimit {
		t.Fatalf("UsageLimit = %v, %v; want the default %v", v, err, DefaultUsageLimit)
	}
	for _, v := range []float64{0.85, 1, 0.5} {
		if err := s.SetUsageLimit(ctx, v); err != nil {
			t.Fatalf("SetUsageLimit(%v): %v", v, err)
		}
		if got, err := s.UsageLimit(ctx); err != nil || got != v {
			t.Errorf("UsageLimit = %v, %v after setting %v", got, err, v)
		}
	}
	for _, bad := range []float64{0, -0.1, 1.01} {
		if err := s.SetUsageLimit(ctx, bad); err == nil {
			t.Errorf("SetUsageLimit(%v) was kept", bad)
		}
	}
	if got, _ := s.UsageLimit(ctx); got != 0.5 {
		t.Errorf("UsageLimit = %v after refused values, want 0.5", got)
	}
}
