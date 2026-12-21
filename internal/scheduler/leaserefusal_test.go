package scheduler

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/pushcheck"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// gitIn runs git in dir with no user or system config.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// unleasedPush is the real push check's refusal of DEV-1's branch, which
// changes db/x.go and api/y.go in run runID's surfaces db and api, on
// neither of which DEV-1 holds a lease: a stall a real ticket once hit.
func unleasedPush(t *testing.T, st *store.Store, runID int64) error {
	t.Helper()
	ctx := context.Background()
	for _, name := range []string{"db", "api"} {
		if err := st.SaveSurface(ctx, store.Surface{RunID: runID, Name: name, Paths: []string{name + "/"}}); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "base")
	gitIn(t, dir, "checkout", "-q", "-b", "afm/dev-1")
	for _, f := range []string{"db/x.go", "api/y.go"} {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("package x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "work")
	c, err := pushcheck.New(st, runID, "main", "")
	if err != nil {
		t.Fatal(err)
	}
	err = c.Check(ctx, "DEV-1", dir, "afm/dev-1")
	if !errors.Is(err, pushcheck.ErrUnleased) {
		t.Fatalf("push check = %v, want ErrUnleased", err)
	}
	return err
}

// A ticket held by the once-a-plan retry rule after a push-check lease
// refusal says the rule and names the refused files and their surfaces,
// whether its retry was in this run or an earlier run of the same plan.
func TestAHoldAfterALeaseRefusalNamesTheRuleAndTheSurfaces(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		earlier bool // retried in an earlier run of the plan, not this one
		rule    string
	}{
		{name: "retried in this run", rule: "it stalled again after a retry, and a ticket is retried once a plan"},
		{name: "retried in an earlier run of the plan", earlier: true,
			rule: "it stalled again after a retry in an earlier run of this plan, and a ticket is retried once a plan"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r, a := stallRig(t, plan.StallRetry)
			s := r.brokered(t, 1, a)
			l := newLoop()
			if c.earlier {
				retriedEarlier(t, r, true)
			} else {
				l.retried["DEV-1"] = true
			}
			if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateStalled}); err != nil {
				t.Fatal(err)
			}
			st := &stalled{t: readyTicket("DEV-1"), attempt: 2, cause: unleasedPush(t, r.store, r.runID),
				ref: "refs/afm/recovery/DEV-1/2", kept: "worktree /wt/DEV-1"}
			s.onStall(ctx, l, st)
			if len(l.stalls) != 0 || len(a.stallsSeen()) != 0 {
				t.Errorf("stall left for the architect (%v, asked %d), want it held by the retry rule", l.stalls, len(a.stallsSeen()))
			}
			assertHeld(t, r, EventStalled, EventStallHeld)
			for _, want := range []string{c.rule, "db/x.go (surface db)", "api/y.go (surface api)", "holds no lease"} {
				assertHeldComment(t, r, want)
			}
		})
	}
}
