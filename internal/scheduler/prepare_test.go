package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// preparing is a real sandbox manager whose prepare steps are cmds.
func (r repo) preparing(t *testing.T, cmds ...string) *sandbox.Manager {
	t.Helper()
	m, err := sandbox.New(sandbox.Config{Repo: r.operator, Root: r.root, Base: "main", Remote: "origin", Prepare: cmds})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The Spark tests need a git-ignored jar
// that only the in-stack setup fetched, after the builder had tried the
// tests on the host. A recipe's prepare step fetches it into the new
// worktree once, before the builder starts.
func TestAPrepareStepRunsOncePerNewWorktreeBeforeTheBuilder(t *testing.T) {
	t.Parallel()
	g := newRepo(t)
	runs := filepath.Join(t.TempDir(), "runs")
	m := g.preparing(t, "mkdir -p lib && printf jar > lib/postgresql.jar && echo $AFM_TICKET >> "+runs)
	r := newRig(t, "DEV-1")
	var mu sync.Mutex
	var sawJar []bool
	r.builder.onStart = func(key string) {
		_, err := os.Stat(filepath.Join(g.root, strings.ToLower(key), "lib", "postgresql.jar"))
		mu.Lock()
		sawJar = append(sawJar, err == nil)
		mu.Unlock()
	}
	s := r.scheduler(t, 1)
	s.d.Sandboxes = m
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(sawJar, []bool{true}) {
		t.Errorf("builder starts saw the jar: %v, want one start that saw it", sawJar)
	}
	data, err := os.ReadFile(runs)
	if err != nil {
		t.Fatalf("the prepare step never ran: %v", err)
	}
	if got := strings.Fields(string(data)); !slices.Equal(got, []string{"DEV-1"}) {
		t.Errorf("prepare ran for %q, want once for DEV-1", got)
	}
}

// A failing prepare step holds the ticket for a person with its output, at
// once: no builder starts and the architect is not asked, as no builder
// could fix it.
func TestAFailingPrepareStepHoldsTheTicketWithItsOutput(t *testing.T) {
	t.Parallel()
	g := newRepo(t)
	m := g.preparing(t, "echo 'sha256 mismatch: lib/postgresql-42.7.4.jar' >&2; exit 1")
	r, a := stallRig(t, plan.StallRetry)
	s := r.brokered(t, 1, a)
	s.d.Sandboxes = m
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(r.builder.starts); n != 0 {
		t.Errorf("%d builder sessions started, want none", n)
	}
	if n := len(a.stallsSeen()); n != 0 {
		t.Errorf("architect asked %d times, want never", n)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateHeld {
		t.Errorf("state = %q, want held", tk.State)
	}
	if got, want := stallKinds(t, r), []string{EventStalled, EventStallHeld}; !slices.Equal(got, want) {
		t.Errorf("stall events = %v, want %v", got, want)
	}
	assertHeldComment(t, r, "sha256 mismatch: lib/postgresql-42.7.4.jar")
	if _, why := r.stallState(t); !strings.Contains(why, "sha256 mismatch") {
		t.Errorf("stall reason = %q, want the step's output, as the API shows it", why)
	}
}
