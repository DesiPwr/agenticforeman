package store

import (
	"context"
	"testing"
)

// A switch for what afm does without asking is kept with who set it and
// when; one never set is not listed, so its default applies.
func TestSwitchesAreKeptWithWhoSetThem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	if got, err := s.Switches(ctx); err != nil || len(got) != 0 {
		t.Fatalf("switches of a new store = %+v, %v; want none", got, err)
	}
	if err := s.SetSwitch(ctx, Switch{Name: "merge_ready", On: true, By: "ann"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSwitch(ctx, Switch{Name: "merge_ready", On: false, By: "bob"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSwitch(ctx, Switch{Name: "reach_when_away", On: true, By: "ann"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Switches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "merge_ready" || got[0].On || got[0].By != "bob" || got[0].At.IsZero() ||
		got[1].Name != "reach_when_away" || !got[1].On {
		t.Fatalf("switches = %+v; want merge_ready off by bob, then reach_when_away on", got)
	}
	if err := s.SetSwitch(ctx, Switch{Name: " ", On: true}); err == nil {
		t.Error("a switch with no name was kept")
	}
}
