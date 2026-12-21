package worker

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// checkLog is a file a check run writes in the worktree, and its body.
const (
	checkLog = "api.log"
	coverage = "check log\n"
)

// leftover is a builder whose first turn commits its own file, leaves a
// check's coverage.out in the worktree and a file of its own uncommitted,
// and reports done; its next turn commits that file.
type leftover struct {
	mu      sync.Mutex
	prompts []string
}

func (*leftover) Name() string                       { return "fake" }
func (*leftover) Capabilities() []runtime.Capability { return nil }
func (b *leftover) Resume(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	return b.Start(ctx, req)
}

func (b *leftover) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	b.mu.Lock()
	b.prompts = append(b.prompts, req.Prompt)
	n := len(b.prompts)
	b.mu.Unlock()
	run := func(args ...string) error {
		return exec.CommandContext(ctx, "git", append([]string{"-C", req.Dir}, args...)...).Run() //nolint:gosec // a test fake
	}
	done := runtime.Result{SessionID: "s1", Report: &runtime.Report{Status: "done", Summary: "built"}}
	if n > 1 {
		if err := run("add", "notes.txt"); err != nil {
			return runtime.Result{}, err
		}
		return done, run("commit", "-q", "-m", "feat(widgets): DEV-7 keep the notes")
	}
	for name, body := range map[string]string{"own.go": "package own\n", checkLog: coverage, "notes.txt": "notes\n"} {
		if err := os.WriteFile(filepath.Join(req.Dir, name), []byte(body), 0o600); err != nil {
			return runtime.Result{}, err //nolint:wrapcheck // a test fake
		}
	}
	if err := run("add", "own.go"); err != nil {
		return runtime.Result{}, err
	}
	return done, run("commit", "-q", "-m", "feat(widgets): DEV-7 own")
}

// A worker never commits for its builder, as the conductor never does:
// the check output a run left in the worktree is put back, not pushed,
// and a builder that reports done with its own work uncommitted is sent
// back to commit it in the repo's shape.
func TestAWorkerPushesOnlyWhatItsBuilderCommitted(t *testing.T) {
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "w", "GIT_AUTHOR_EMAIL": "w@example.com",
		"GIT_COMMITTER_NAME": "w", "GIT_COMMITTER_EMAIL": "w@example.com", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.DevNull} {
		t.Setenv(k, v)
	}
	remote := bareRemote(t)
	fake := &fakeConductor{leaseEvents: checkWrote(t, checkLog, coverage),
		grants: []*workerproto.WorkGrant{{Lease: "LEASE1234567", Run: 3, Task: workerproto.TaskBuild, Role: "builder",
			Ticket: workerproto.Ticket{Key: "DEV-7", Title: "Show"}, Remote: remote,
			Plan: workerproto.PlanPart{Repo: "acme/web", Branch: "afm/dev-7", Base: "main"}}}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	builder := &leftover{}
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
	files := gitIn(t, remote, "ls-tree", "--name-only", "afm/dev-7")
	if strings.Contains(files, checkLog) || !strings.Contains(files, "own.go") || !strings.Contains(files, "notes.txt") {
		t.Errorf("the pushed branch holds %q; want the builder's own.go and notes.txt and not the check's %s", files, checkLog)
	}
	if subjects := gitIn(t, remote, "log", "--format=%s", "afm/dev-7"); strings.Contains(subjects, "work of builder turn") {
		t.Errorf("afm committed for the builder:\n%s", subjects)
	}
	builder.mu.Lock()
	defer builder.mu.Unlock()
	if len(builder.prompts) != 2 || !strings.Contains(builder.prompts[1], "notes.txt") || strings.Contains(builder.prompts[1], checkLog) {
		t.Errorf("prompts %q; want the builder sent back once to commit notes.txt, and told nothing of the check's output", builder.prompts)
	}
}

// checkWrote is the conductor's record that a check wrote path with body.
func checkWrote(t *testing.T, path, body string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", "hash-object", "--stdin")
	cmd.Stdin = strings.NewReader(body)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	w, _ := json.Marshal(checkoutput.Wrote{Check: "make test", Files: []checkoutput.File{{Path: path, After: strings.TrimSpace(string(out)), Check: "make test", Run: 1}}})
	evs, _ := json.Marshal([]api.Event{{ID: 1, RunID: 3, Kind: checkoutput.EventWrote, Subject: "DEV-7", Body: string(w)}})
	return string(evs)
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}
