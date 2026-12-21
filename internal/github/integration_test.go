//go:build integration

package github

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
)

// TestLiveReadOnly reads this repository's own pull requests through the real
// gh. It only reads: a test PR cannot be deleted afterwards. Run with GH_TOKEN
// set for an account that can read the repo.
func TestLiveReadOnly(t *testing.T) {
	if _, err := exec.LookPath("gh"); err != nil {
		t.Skip("not run: gh is not on PATH")
	}
	if os.Getenv("GH_TOKEN") == "" {
		t.Skip("not run: GH_TOKEN is not set")
	}
	c, err := New(Config{Repo: "DesiPwr/agenticforeman"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// PR 5 was squash-merged on 26 Nov 2026 as 815a187.
	st, err := c.State(ctx, 5)
	if err != nil {
		t.Fatalf("State(5): %v", err)
	}
	if st.State != Merged || st.MergeCommit != "815a187fb6bdc7106c4ea2217db8cf322603497a" {
		t.Errorf("State(5) = %+v, want MERGED at 815a187", st)
	}
	if _, found, err := c.FindOpen(ctx, "feat/dev-25-worktree"); err != nil || found {
		t.Errorf("FindOpen on a merged branch = found %v, err %v; want none open", found, err)
	}
	if _, err := c.State(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Errorf("State(999999) err = %v, want ErrNotFound", err)
	}

	// Through the REST API, asking twice: the second answer must be a 304,
	// which is what keeps polling free.
	p, changed, err := c.pull(ctx, 5)
	if err != nil || !changed || p.State != Merged {
		t.Fatalf("first REST read of 5 = %+v, changed %v, %v; want merged", p, changed, err)
	}
	if _, changed, err := c.pull(ctx, 5); err != nil || changed {
		t.Errorf("second REST read of 5: changed %v, %v; want a 304", changed, err)
	}
}
