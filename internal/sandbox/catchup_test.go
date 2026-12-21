package sandbox

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// heldWork is DEV-1's worktree as a hold left it: work committed on its
// branch, never pushed.
func heldWork(ctx context.Context, t *testing.T, m *Manager, name string) Sandbox {
	t.Helper()
	sb, err := m.Create(ctx, "DEV-1", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	writeFile(t, sb.Dir, name, "built by DEV-1\n")
	git(t, sb.Dir, "add", name)
	git(t, sb.Dir, "commit", "-q", "-m", "work on DEV-1")
	return sb
}

func TestCatchUpMergesAMovedBaseIntoAnUnpushedBranch(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb := heldWork(ctx, t, m, "page.txt")
	before := git(t, sb.Dir, "rev-parse", "HEAD")
	base := f.moveBase(t, "api.txt", "the producer's api\n")

	merge, err := m.CatchUp(ctx, sb)
	if err != nil || merge.Conflicts != nil {
		t.Fatalf("CatchUp = %+v, %v; want a clean merge", merge, err)
	}
	if merge.Tip != before || merge.Base != base {
		t.Errorf("CatchUp = %+v, want tip %s and base %s", merge, before, base)
	}
	if !reflect.DeepEqual(merge.Files, []string{"api.txt"}) || !reflect.DeepEqual(merge.Commits, []string{"base moves: api.txt"}) {
		t.Errorf("CatchUp files %v, commits %v; want what the base brought in", merge.Files, merge.Commits)
	}
	// A merge commit, never a rebase: the branch's own commit is a parent.
	parents := strings.Fields(git(t, sb.Dir, "log", "-1", "--format=%P"))
	if want := []string{before, base}; !reflect.DeepEqual(parents, want) {
		t.Errorf("HEAD parents = %v, want the branch then the base %v", parents, want)
	}
	if got := readFile(t, sb.Dir, "api.txt"); got != "the producer's api\n" {
		t.Errorf("api.txt = %q, want the base's", got)
	}
}

func TestCatchUpLeavesConflictsToResolve(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb := heldWork(ctx, t, m, "README.md")
	f.moveBase(t, "README.md", "the base's own edit\n")

	merge, err := m.CatchUp(ctx, sb)
	if err != nil {
		t.Fatalf("CatchUp: %v", err)
	}
	if !reflect.DeepEqual(merge.Conflicts, []string{"README.md"}) {
		t.Errorf("CatchUp conflicts = %v, want README.md", merge.Conflicts)
	}
	if left, err := m.Resolved(ctx, sb, merge); !reflect.DeepEqual(left, []string{"README.md"}) || err != nil {
		t.Errorf("Resolved = %v, %v; want README.md still in conflict", left, err)
	}
	writeFile(t, sb.Dir, "README.md", "both\n")
	git(t, sb.Dir, "commit", "-q", "-am", "resolve")
	// The base moving on again since does not undo a resolved merge.
	f.moveBase(t, "later.txt", "x\n")
	if _, err := m.BaseHead(ctx); err != nil {
		t.Fatal(err)
	}
	if left, err := m.Resolved(ctx, sb, merge); left != nil || err != nil {
		t.Errorf("Resolved = %v, %v; want the merge committed", left, err)
	}
}

func TestResolvedRefusesARebase(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb := heldWork(ctx, t, m, "README.md")
	f.moveBase(t, "README.md", "the base's own edit\n")
	merge, err := m.CatchUp(ctx, sb)
	if err != nil {
		t.Fatal(err)
	}
	git(t, sb.Dir, "merge", "--abort")
	if _, err := m.Resolved(ctx, sb, merge); !errors.Is(err, ErrBaseNotMerged) {
		t.Errorf("Resolved after an aborted merge = %v, want ErrBaseNotMerged", err)
	}
	git(t, sb.Dir, "reset", "-q", "--hard", merge.Base)
	if _, err := m.Resolved(ctx, sb, merge); !errors.Is(err, ErrRebased) {
		t.Errorf("Resolved after a reset onto the base = %v, want ErrRebased", err)
	}
}

func TestCatchUpLeavesABranchWithTheBaseAlone(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb := heldWork(ctx, t, m, "page.txt")
	before := git(t, sb.Dir, "rev-parse", "HEAD")

	merge, err := m.CatchUp(ctx, sb)
	if err != nil || !reflect.DeepEqual(merge, Merge{}) {
		t.Fatalf("CatchUp = %+v, %v; want nothing merged", merge, err)
	}
	if after := git(t, sb.Dir, "rev-parse", "HEAD"); after != before {
		t.Errorf("HEAD moved from %s to %s", before, after)
	}
}

// TestDryCatchUp checks the dry merge a continued ticket is tested with:
// it says whether the base moved and what would conflict, and leaves the
// branch and worktree as they were.
func TestDryCatchUp(t *testing.T) {
	tests := []struct {
		name      string
		moveBase  string // a file the base changes; none leaves the base where the branch was cut
		wantMoved bool
		wantConf  []string
	}{
		{"base already in the branch", "", false, nil},
		{"base moved with no conflicting change", "api.txt", true, nil},
		{"base conflicts", "page.txt", true, []string{"page.txt"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkDryCatchUp(t, tt.moveBase, tt.wantMoved, tt.wantConf) })
	}
}

// checkDryCatchUp tries the base on DEV-1's held work after the base
// changes moveBase, if it names a file.
func checkDryCatchUp(t *testing.T, moveBase string, wantMoved bool, wantConf []string) {
	t.Helper()
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb := heldWork(ctx, t, m, "page.txt")
	before := git(t, sb.Dir, "rev-parse", "HEAD")
	var base string
	if moveBase != "" {
		base = f.moveBase(t, moveBase, "the base's own edit\n")
	}

	dry, err := m.DryCatchUp(ctx, sb)
	if err != nil {
		t.Fatalf("DryCatchUp: %v", err)
	}
	if moved := dry.Base != ""; moved != wantMoved || (moved && dry.Base != base) {
		t.Errorf("DryCatchUp base = %q, want moved %v to %s", dry.Base, wantMoved, base)
	}
	if !reflect.DeepEqual(dry.Conflicts, wantConf) {
		t.Errorf("DryCatchUp conflicts = %v, want %v", dry.Conflicts, wantConf)
	}
	if after := git(t, sb.Dir, "rev-parse", "HEAD"); after != before {
		t.Errorf("HEAD moved from %s to %s", before, after)
	}
	if st := git(t, sb.Dir, "status", "--porcelain"); st != "" {
		t.Errorf("worktree changed:\n%s", st)
	}
}
