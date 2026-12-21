package worker

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// unshaped is a builder whose first turn commits its work with a subject
// out of the repo's shape, and whose next turn commits what is staged with
// the subject in shape.
type unshaped struct {
	mu      sync.Mutex
	prompts []string
}

func (*unshaped) Name() string                       { return "fake" }
func (*unshaped) Capabilities() []runtime.Capability { return nil }
func (b *unshaped) Resume(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	return b.Start(ctx, req)
}

func (b *unshaped) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	b.mu.Lock()
	b.prompts = append(b.prompts, req.Prompt)
	n := len(b.prompts)
	b.mu.Unlock()
	run := func(args ...string) error {
		return exec.CommandContext(ctx, "git", append([]string{"-C", req.Dir}, args...)...).Run() //nolint:gosec // a test fake
	}
	done := runtime.Result{SessionID: "s1", Report: &runtime.Report{Status: "done", Summary: "built"}}
	if n > 1 {
		return done, run("commit", "-q", "-m", "feat(widgets): show the widgets (DEV-7)")
	}
	if err := os.WriteFile(filepath.Join(req.Dir, "widgets.go"), []byte("package widgets\n"), 0o600); err != nil {
		return runtime.Result{}, err //nolint:wrapcheck // a test fake
	}
	if err := run("add", "widgets.go"); err != nil {
		return runtime.Result{}, err
	}
	return done, run("commit", "-q", "-m", "feat: DEV-7 show the widgets")
}

// a worker holds its builder's commits to the repo's commit shape
// before it pushes, as the conductor does: a subject out of shape is
// refused to the builder with the shape, and what reaches the remote is
// the reworded commit.
func TestAWorkerRefusesCommitsOutOfTheReposShape(t *testing.T) {
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "w", "GIT_AUTHOR_EMAIL": "w@example.com",
		"GIT_COMMITTER_NAME": "w", "GIT_COMMITTER_EMAIL": "w@example.com", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.DevNull} {
		t.Setenv(k, v)
	}
	remote := bareRemote(t)
	fake := &fakeConductor{grants: []*workerproto.WorkGrant{{Lease: "LEASE1234567", Run: 3, Task: workerproto.TaskBuild, Role: "builder",
		Ticket: workerproto.Ticket{Key: "DEV-7", Title: "Show the widgets"}, Remote: remote,
		Plan:           workerproto.PlanPart{Repo: "acme/web", Branch: "afm/dev-7", Base: "main"},
		CommitTemplate: "{type}({scope}): {summary} ({KEY})"}}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	builder := &unshaped{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{Machine: "ann", Conductor: srv.URL, Client: NewClient(srv.URL, "ann", token("t"), nil),
			Home: t.TempDir(), Poll: 5 * time.Millisecond, Runtime: builder, Hub: hubCmd, Hooks: hooks})
	}()
	waitFor(t, func() bool { return len(fake.sent("/workers/ann/results")) > 0 })
	cancel()
	<-done
	if res := fake.sent("/workers/ann/results")[0].(*workerproto.Result); res.Outcome != workerproto.OutcomeDone {
		t.Fatalf("result %+v; want done", res)
	}
	subjects := gitIn(t, remote, "log", "--format=%s", "main..afm/dev-7")
	if subjects != "feat(widgets): show the widgets (DEV-7)" {
		t.Errorf("pushed commits %q; want only the reworded one in the repo's shape", subjects)
	}
	if files := gitIn(t, remote, "ls-tree", "--name-only", "afm/dev-7"); !strings.Contains(files, "widgets.go") {
		t.Errorf("the pushed branch holds %q; want the builder's widgets.go", files)
	}
	builder.mu.Lock()
	defer builder.mu.Unlock()
	if len(builder.prompts) != 2 {
		t.Fatalf("prompts %q; want the builder sent back once to reword its commit", builder.prompts)
	}
	for _, want := range []string{"feat: DEV-7 show the widgets", "{type}({scope}): {summary} ({KEY})"} {
		if !strings.Contains(builder.prompts[1], want) {
			t.Errorf("rewording prompt lacks %q:\n%s", want, builder.prompts[1])
		}
	}
}
