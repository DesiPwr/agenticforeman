package app

import (
	"context"
	"path/filepath"
	"testing"
)

func TestReleaseTrialIsWhatTheServerTookAndHowItHasDone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	read := releaseTrial(st)
	if got, err := read(ctx); err != nil || got != nil {
		t.Fatalf("trial before the server took a release = %+v, %v; want none", got, err)
	}
	if err := takeRelease(ctx, st, "v0.1.114"); err != nil {
		t.Fatal(err)
	}
	got, err := read(ctx)
	if err != nil || got == nil || got.Since.IsZero() || got.Finished != 0 || got.Failed != 0 {
		t.Fatalf("trial = %+v, %v; want the release just taken, with no runs", got, err)
	}
}

// A build that is not a release, as in tests and dev builds, records
// nothing: no proven server could take it.
func TestTakeReleaseSkipsABuildThatIsNotARelease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	for _, v := range []string{"", "devel", "v0.1.114-0.20261210-abcdef+dirty"} {
		if err := takeRelease(ctx, st, v); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := releaseTrial(st)(ctx); err != nil || got != nil {
		t.Fatalf("trial = %+v, %v; want none", got, err)
	}
}
