package githubtracker

import (
	"context"
	"slices"
	"testing"
)

// Ping reads the repository itself, one call whatever its issues, and
// fails for a repository GitHub does not show.
func TestPingReadsTheRepositoryOnly(t *testing.T) {
	t.Parallel()
	f := newFake()
	for range 50 {
		f.add(fakeIssue{title: "t", body: criteria, labels: []string{StatusLabel("Todo")}})
	}
	if err := newTracker(t, f).Ping(context.Background()); err != nil {
		t.Fatalf("Ping = %v", err)
	}
	if want := []string{"GET repos/o/r"}; !slices.Equal(f.calls, want) {
		t.Errorf("calls = %v, want %v", f.calls, want)
	}
	f.repo = "o/gone"
	if err := newTracker(t, f).Ping(context.Background()); err == nil {
		t.Error("Ping of a repository GitHub does not show = nil, want an error")
	}
}
