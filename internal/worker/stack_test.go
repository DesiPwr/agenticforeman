package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// stackDocker is Docker for a stack: it reads the repo's Compose config,
// brings the project up and down, and runs in-stack checks, which fail
// with checkOut, recording every call.
type stackDocker struct {
	mu       sync.Mutex
	calls    []string
	checkOut string
	missing  string // an image this machine does not have
}

func (d *stackDocker) Run(_ context.Context, _ string, args ...string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	call := strings.Join(args, " ")
	d.calls = append(d.calls, call)
	switch {
	case d.missing != "" && slices.Contains(args, "inspect") && slices.Contains(args, d.missing):
		return "", errors.New("Error response from daemon: No such image: " + d.missing)
	case slices.Contains(args, "afm-check"):
		return d.checkOut, errors.New("exit status 1")
	case slices.Contains(args, "config"):
		return `{"name":"x","services":{"app":{"image":"busybox","networks":{"default":null}}},"networks":{"default":{}}}`, nil
	}
	return "", nil
}

func (d *stackDocker) RunEnv(ctx context.Context, dir string, _ []string, args ...string) (string, error) {
	return d.Run(ctx, dir, args...)
}

func (d *stackDocker) called(part string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.ContainsFunc(d.calls, func(c string) bool { return strings.Contains(c, part) })
}

// oneTurn is a builder that writes and commits a file in its worktree and
// reports done, keeping each request.
type oneTurn struct {
	mu    sync.Mutex
	reqs  []runtime.Request
	stack []byte // the ticket's stack file, as it was during the last turn
}

func (*oneTurn) Name() string                       { return "fake" }
func (*oneTurn) Capabilities() []runtime.Capability { return nil }
func (b *oneTurn) Start(_ context.Context, req runtime.Request) (runtime.Result, error) {
	b.mu.Lock()
	b.reqs = append(b.reqs, req)
	b.stack, _ = os.ReadFile(filepath.Join(req.Dir, "..", "..", "stack.json"))
	b.mu.Unlock()
	if err := os.WriteFile(filepath.Join(req.Dir, "widgets.txt"), []byte("widgets\n"), 0o600); err != nil {
		return runtime.Result{}, err //nolint:wrapcheck // a test fake
	}
	for _, args := range [][]string{{"add", "widgets.txt"}, {"commit", "-q", "--allow-empty", "-m", "feat(widgets): DEV-7 widgets"}} {
		if out, err := exec.CommandContext(context.Background(), "git", append([]string{"-C", req.Dir}, args...)...).CombinedOutput(); err != nil {
			return runtime.Result{}, fmt.Errorf("git %v: %w: %s", args, err, out)
		}
	}
	return runtime.Result{SessionID: "s1", Report: &runtime.Report{Status: "done", Summary: "built"}}, nil
}
func (b *oneTurn) Resume(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	return b.Start(ctx, req)
}

// bareRemote is a bare repo with one commit on main.
func bareRemote(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	remote := filepath.Join(dir, "remote.git")
	for _, args := range [][]string{{"init", "-q", "--bare", "-b", "main", remote}, {"clone", "-q", remote, filepath.Join(dir, "seed")},
		{"-C", filepath.Join(dir, "seed"), "commit", "-q", "--allow-empty", "-m", "first"}, {"-C", filepath.Join(dir, "seed"), "push", "-q", "origin", "HEAD:main"}} {
		if out, err := exec.CommandContext(context.Background(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return remote
}

// a ticket of a repo with a stack is built on the worker with
// its stack: the worker brings the repo's stack up for the ticket in its
// own worktree, records it on the conductor, tells the builder of it,
// runs the gate's in-stack checks in it, and takes it down at the end.
func TestAStackedTicketBuildsWithItsStackOnTheWorker(t *testing.T) {
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "w", "GIT_AUTHOR_EMAIL": "w@example.com",
		"GIT_COMMITTER_NAME": "w", "GIT_COMMITTER_EMAIL": "w@example.com", "GIT_CONFIG_NOSYSTEM": "1"} {
		t.Setenv(k, v)
	}
	fake := &fakeConductor{grants: []*workerproto.WorkGrant{{Lease: "LEASE1234567", Run: 3, Task: workerproto.TaskBuild, Role: "builder",
		Ticket: workerproto.Ticket{Key: "DEV-7", Title: "Show", Criteria: []string{"It shows"}}, Remote: bareRemote(t),
		Plan: workerproto.PlanPart{Repo: "acme/web", Branch: "afm/dev-7", Base: "main"},
		Gate: workerproto.GateSpec{Here: true, MaxRounds: 0, CheckTimeout: time.Minute},
		Stack: &workerproto.StackSpec{Files: []string{"compose.yml"}, RunnerImage: "afm-runner:1", TestCommand: "go test -run {test} {package}",
			Checks: []string{"make itest"}}}}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	docker := &stackDocker{checkOut: "itest: the widgets table is missing"}
	builder := &oneTurn{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{Machine: "ann", Conductor: srv.URL, Client: NewClient(srv.URL, "ann", token("t"), nil),
			Home: t.TempDir(), Poll: 5 * time.Millisecond, Runtime: builder, Hub: hubCmd, Hooks: hooks, Docker: docker})
	}()
	waitFor(t, func() bool { return len(fake.sent("/workers/ann/results")) > 0 })
	cancel()
	<-done
	res := fake.sent("/workers/ann/results")[0].(*workerproto.Result)
	if res.Outcome != workerproto.OutcomeStalled || !strings.Contains(res.Why, "in-stack: make itest") {
		t.Fatalf("result %+v; want the gate's in-stack check, run here, to have failed it", res)
	}

	// the in-stack check waited for the conductor's check queue
	// and told it when it ended.
	asks, ends := fake.sent("/workers/ann/checks/admit"), fake.sent("/workers/ann/checks/done")
	if len(asks) != 1 || asks[0].(*workerproto.CheckAdmit).Check != "in-stack: make itest" ||
		asks[0].(*workerproto.CheckAdmit).Repo != "acme/web" || len(ends) != 1 {
		t.Errorf("check queue asks = %v, ends = %v; want the in-stack check admitted by the conductor once, and its end", asks, ends)
	}
	if !docker.called("up --detach --wait") || !docker.called("-p w"+"lease123-dev-7") {
		t.Errorf("the stack was not brought up for the ticket on the worker: %v", docker.calls)
	}
	var kinds []string
	for _, m := range fake.sent("/workers/ann/events") {
		kinds = append(kinds, m.(*workerproto.EventReport).Event)
	}
	if !slices.Contains(kinds, sandbox.EventStack) || !slices.Contains(kinds, sandbox.EventStackCheck) {
		t.Errorf("events = %v; want the stack and its in-stack check recorded on the conductor", kinds)
	}
	builder.mu.Lock()
	first, stack := builder.reqs[0], builder.stack
	builder.mu.Unlock()
	checkStackFile(t, stack)
	if !strings.Contains(first.Prompt, "Docker Compose project w") || !strings.Contains(first.Dir, filepath.Join("trees", "dev-7")) {
		t.Errorf("builder got dir %s and prompt:\n%s\nwant the stack's worktree and its project", first.Dir, first.Prompt)
	}
	if !docker.called("down --volumes") {
		t.Error("the ticket's stack was left up once its work here ended")
	}
}

// checkStackFile checks the stack file a worker wrote for its agents' hub
// names what one test in the stack needs: without the Compose file, Docker
// reads the worktree as one and every stack_test fails.
func checkStackFile(t *testing.T, raw []byte) {
	t.Helper()
	var f StackFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("read the stack file %q: %v", raw, err)
	}
	st := f.Stack
	if filepath.Base(st.ComposeFile) != "wlease123-dev-7.json" || st.Project != "wlease123-dev-7" || st.Health != sandbox.HealthHealthy ||
		!st.InStack || st.RunnerImage != "afm-runner:1" || st.TestCommand != "go test -run {test} {package}" || st.Timeout != time.Minute {
		t.Errorf("stack file = %+v; want the stack as the worker brought it up, with its Compose file", st)
	}
}

// packAt is a pack folder in its own git repo whose one commit holds a
// stack's Compose file at stacks/web/compose.yaml, and that commit.
func packAt(t *testing.T) (dir, version string) {
	t.Helper()
	dir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "stacks", "web"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stacks", "web", "compose.yaml"), []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "add", "."}, {"-C", dir, "commit", "-q", "-m", "pack"}} {
		if out, err := exec.CommandContext(context.Background(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	out, err := exec.CommandContext(context.Background(), "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return dir, strings.TrimSpace(string(out))
}

// packedResult runs one grant of a ticket whose stack's Compose file is in
// the pack, at version, on a worker with pack, and returns its result.
func packedResult(t *testing.T, pack, version string, docker *stackDocker) *workerproto.Result {
	t.Helper()
	fake := &fakeConductor{grants: []*workerproto.WorkGrant{{Lease: "LEASE1234567", Run: 3, Task: workerproto.TaskBuild, Role: "builder",
		Ticket: workerproto.Ticket{Key: "DEV-7", Title: "Show"}, Remote: bareRemote(t),
		Plan: workerproto.PlanPart{Repo: "acme/web", Branch: "afm/dev-7", Base: "main"},
		Gate: workerproto.GateSpec{CheckTimeout: time.Minute},
		Stack: &workerproto.StackSpec{Files: []string{filepath.Join("stacks", "web", "compose.yaml"), "compose.test.yml"},
			InPack: []bool{true, false}, PackVersion: version, RunnerImage: "afm-runner-web:1"}}}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{Machine: "ann", Conductor: srv.URL, Client: NewClient(srv.URL, "ann", token("t"), nil),
			Home: t.TempDir(), Poll: 5 * time.Millisecond, Runtime: &oneTurn{}, Hub: hubCmd, Hooks: hooks, Docker: docker, Pack: pack})
	}()
	waitFor(t, func() bool { return len(fake.sent("/workers/ann/results")) > 0 })
	cancel()
	<-done
	return fake.sent("/workers/ann/results")[0].(*workerproto.Result)
}

func gitIdentity(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "w", "GIT_AUTHOR_EMAIL": "w@example.com",
		"GIT_COMMITTER_NAME": "w", "GIT_COMMITTER_EMAIL": "w@example.com", "GIT_CONFIG_NOSYSTEM": "1"} {
		t.Setenv(k, v)
	}
}

// a worker brings up a stack whose Compose file is in the pack
// from its own copy of the pack, the repo's own files from its worktree.
func TestAWorkerBringsAPackStackUpFromItsOwnPack(t *testing.T) {
	gitIdentity(t)
	pack, version := packAt(t)
	docker := &stackDocker{}
	res := packedResult(t, pack, version, docker)
	if res.Outcome == workerproto.OutcomeRefused {
		t.Fatalf("result %+v; want the ticket built with a matching pack", res)
	}
	if !docker.called("-f "+filepath.Join(pack, "stacks", "web", "compose.yaml")+" -f ") ||
		!docker.called(filepath.Join("trees", "dev-7", "compose.test.yml")) {
		t.Errorf("docker calls = %v; want the pack's file from this machine's pack and the repo's from the worktree", docker.calls)
	}
}

// a worker that cannot bring the stack up as the conductor would
// refuses the ticket, saying why, before bringing anything up: it has no
// pack, another version of it, or not the stack's runner image, which it
// does not build itself.
func TestAWorkerRefusesAPackStackItCannotBringUp(t *testing.T) {
	gitIdentity(t)
	pack, version := packAt(t)
	for _, tt := range []struct {
		name, pack, version string
		missing             bool
		want                []string
	}{
		{"no pack", "", version, false, []string{"no pack", filepath.Join("stacks", "web", "compose.yaml")}},
		{"another pack version", pack, "0123abc", false, []string{version, "0123abc"}},
		{"no runner image", pack, version, true, []string{"afm-runner-web:1", "does not build it"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			docker := &stackDocker{}
			if tt.missing {
				docker.missing = "afm-runner-web:1"
			}
			refusedSaying(t, packedResult(t, tt.pack, tt.version, docker), tt.want)
			if docker.called("compose") {
				t.Errorf("docker calls = %v; want no stack brought up", docker.calls)
			}
		})
	}
}

// refusedSaying fails t unless res refused the ticket naming each of want.
func refusedSaying(t *testing.T, res *workerproto.Result, want []string) {
	t.Helper()
	if res.Outcome != workerproto.OutcomeRefused {
		t.Fatalf("result %+v; want the ticket refused", res)
	}
	for _, w := range want {
		if !strings.Contains(res.Why, w) {
			t.Errorf("why = %q; want it to name %q", res.Why, w)
		}
	}
}
