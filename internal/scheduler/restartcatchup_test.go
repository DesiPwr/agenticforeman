package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Each afm restart merged the base into a
// ticket's branch before its builder resumed, though the base brought only
// files from other areas, and the builder then ran every check again. A
// ticket continued after a restart is now tested with a dry merge first:
// a clean one leaves the branch as it is, a conflicting one is merged so
// the builder resolves it.
func TestARestartMergesTheBaseOnlyWhenItConflicts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		baseFile  string // the file the base changes after the branch was cut
		wantMoved bool   // the branch head moved before the builder resumed
		wantKind  string
	}{
		{"base moved with no conflicting change", "catalog/list.go", false, EventBaseNotMerged},
		{"base conflicts", "web/page.ts", true, EventBaseMerged},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkRestartCatchUp(t, tt.baseFile, tt.wantMoved, tt.wantKind) })
	}
}

func checkRestartCatchUp(t *testing.T, baseFile string, wantMoved bool, wantKind string) {
	t.Helper()
	ctx := context.Background()
	g := newRepo(t)
	m := g.manager(t)
	sb, err := m.Create(ctx, "DEV-1", "Title DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	g.commit(t, sb.Dir, "web/page.ts", "page\n", "feat(web): page (DEV-1)")
	before := gitOut(t, sb.Dir, "rev-parse", "HEAD")
	g.commit(t, g.operator, baseFile, "the base's own\n", "feat: another area")
	runGit(t, g.operator, "push", "-q", "origin", "main")

	r := newRig(t, "DEV-1")
	r.tracker.state["DEV-1"] = "In Progress"
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateBuilding, Branch: sb.Branch, Attempts: 1}, "sess-1")
	var mu sync.Mutex
	var heads []string
	r.builder.onResume = func(string) {
		// A conflicting merge leaves HEAD where it was with MERGE_HEAD set.
		h := gitOut(t, sb.Dir, "rev-parse", "HEAD")
		if _, err := os.Stat(gitOut(t, sb.Dir, "rev-parse", "--git-path", "MERGE_HEAD")); err == nil {
			h += " merging"
		}
		mu.Lock()
		heads = append(heads, h)
		mu.Unlock()
	}
	s := r.scheduler(t, 1)
	s.d.Sandboxes, s.d.Bases = m, m
	_ = finish(t, runAsync(ctx, s))

	mu.Lock()
	defer mu.Unlock()
	if len(heads) == 0 {
		t.Fatal("DEV-1's builder never resumed")
	}
	if moved := heads[0] != before; moved != wantMoved {
		t.Errorf("branch head at resume %s, before %s: moved %v, want %v", heads[0], before, moved, wantMoved)
	}
	merges := baseMergesOf(t, r, "DEV-1")
	left := baseNotMergedOf(t, r, "DEV-1")
	switch wantKind {
	case EventBaseNotMerged:
		if len(merges) != 0 || len(left) != 1 || !strings.Contains(left[0].Reason, "clean") {
			t.Errorf("base merges %+v, left %+v; want the base left unmerged because the dry merge was clean", merges, left)
		}
	case EventBaseMerged:
		if len(left) != 0 || len(merges) != 1 || !slices.Equal(merges[0].Conflicts, []string{"web/page.ts"}) ||
			!strings.Contains(merges[0].Reason, "conflict") {
			t.Errorf("base merges %+v, left %+v; want one merge of the base because the dry merge conflicted", merges, left)
		}
	}
}

func baseNotMergedOf(t *testing.T, r *rig, key string) []BaseNotMerged {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, key, EventBaseNotMerged)
	if err != nil {
		t.Fatal(err)
	}
	var out []BaseNotMerged
	for _, e := range evs {
		var b BaseNotMerged
		if err := json.Unmarshal([]byte(e.Body), &b); err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return strings.TrimSpace(string(out))
}
