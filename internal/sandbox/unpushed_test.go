package sandbox

import (
	"context"
	"reflect"
	"testing"
)

// a ticket's earlier work may move to a worker only when its
// worktree here has nothing the remote branch lacks. Unpushed names the
// commits it would leave behind: none once pushed, the new ones after,
// every one of a branch never pushed, and none when no worktree is here.
func TestUnpushedNamesTheCommitsTheRemoteBranchLacks(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)

	if got, err := m.Unpushed(ctx, "DEV-1", ""); err != nil || got != nil {
		t.Fatalf("Unpushed with no worktree = %v, %v; want none", got, err)
	}

	sb := heldWork(ctx, t, m, "page.txt")
	if got, err := m.Unpushed(ctx, "DEV-1", sb.Branch); err != nil || !reflect.DeepEqual(got, []string{"work on DEV-1"}) {
		t.Errorf("Unpushed of a branch never pushed = %v, %v; want its one commit", got, err)
	}

	git(t, sb.Dir, "push", "-q", "origin", sb.Branch)
	if got, err := m.Unpushed(ctx, "DEV-1", sb.Branch); err != nil || got != nil {
		t.Errorf("Unpushed once pushed = %v, %v; want none", got, err)
	}
	// The worktree's own branch is read when the caller names none.
	if got, err := m.Unpushed(ctx, "DEV-1", ""); err != nil || got != nil {
		t.Errorf("Unpushed once pushed, no branch named = %v, %v; want none", got, err)
	}

	writeFile(t, sb.Dir, "page.txt", "more work\n")
	git(t, sb.Dir, "commit", "-q", "-am", "more work on DEV-1")
	if got, err := m.Unpushed(ctx, "DEV-1", sb.Branch); err != nil || !reflect.DeepEqual(got, []string{"more work on DEV-1"}) {
		t.Errorf("Unpushed after a new commit = %v, %v; want that commit", got, err)
	}
}
