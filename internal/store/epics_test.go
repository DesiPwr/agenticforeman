package store

import (
	"context"
	"errors"
	"testing"
)

// A followed document is an epic's: found by its epic, with its setting to
// apply changes without asking, and stopped and restarted.
func TestFollowAsAnEpic(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	f, err := s.CreateFollow(ctx, IntakeFollow{Path: "/src/product/lookup.md", Name: "lookup", Epic: "DEV-1", Format: "markdown", Repo: "/src/app"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.FollowByEpic(ctx, "DEV-1")
	if err != nil || got.ID != f.ID || got.AutoApply || !got.StoppedAt.IsZero() {
		t.Fatalf("FollowByEpic = %+v, %v; want it, not applying on its own, not stopped", got, err)
	}
	if _, err := s.FollowByEpic(ctx, "DEV-9"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown epic: %v; want ErrNotFound", err)
	}

	if err := s.SetFollowAutoApply(ctx, f.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.FollowByEpic(ctx, "DEV-1"); !got.AutoApply {
		t.Errorf("after setting it: %+v; want AutoApply", got)
	}

	if err := s.StopFollow(ctx, f.ID, "every ticket is done"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.FollowByEpic(ctx, "DEV-1"); got.StoppedAt.IsZero() || got.StopReason != "every ticket is done" {
		t.Errorf("after stopping: %+v; want stopped with the reason", got)
	}
	if err := s.RestartFollow(ctx, f.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.FollowByEpic(ctx, "DEV-1"); !got.StoppedAt.IsZero() || got.StopReason != "" || !got.AutoApply {
		t.Errorf("after restarting: %+v; want following again, the setting kept", got)
	}
	for name, err := range map[string]error{
		"auto apply": s.SetFollowAutoApply(ctx, 99, true), "stop": s.StopFollow(ctx, 99, "x"), "restart": s.RestartFollow(ctx, 99),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s of an unknown follow: %v; want ErrNotFound", name, err)
		}
	}
}
