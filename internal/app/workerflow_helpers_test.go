package app

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// flow is a conductor serving its API behind a recording proxy, with one
// run holding ticket DEV-7, a bare remote, fake GitHub and worker machines
// approved for acme/web.
type flow struct {
	t         *testing.T
	st        *store.Store
	run       store.Run
	b         *backend
	prs       *prsOpened
	wire      *wire
	ts        *httptest.Server
	remote    string
	rw        *conductor.RunWorkers
	tokenFile string
	// servers are the MCP servers each machine's owner added for every
	// project, as JSON; a machine not here has none. No worker reads the
	// real config of whoever runs the test.
	servers map[string]string
}

func newFlow(ctx context.Context, t *testing.T, machines ...string) *flow {
	t.Helper()
	for k, v := range workerSecrets {
		t.Setenv(k, v)
	}
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "w", "GIT_AUTHOR_EMAIL": "w@example.com",
		"GIT_COMMITTER_NAME": "w", "GIT_COMMITTER_EMAIL": "w@example.com", "GIT_CONFIG_NOSYSTEM": "1"} {
		t.Setenv(k, v)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range machines {
		if _, err := st.CreateMachine(ctx, store.Machine{Name: m, Owner: m, State: store.MachineOnline,
			SlotsOffered: 1, SlotsAllowed: 1, ReposOffered: []string{"acme/web"}, ReposAllowed: []string{"acme/web"}}); err != nil {
			t.Fatal(err)
		}
	}
	// The run holds the ticket, as the scheduler records it before placing it.
	if err := st.SaveTicket(ctx, store.Ticket{RunID: run.ID, Key: "DEV-7", State: "building"}); err != nil {
		t.Fatal(err)
	}
	f := &flow{t: t, st: st, run: run, prs: &prsOpened{}, wire: &wire{}, remote: remoteWithMain(t)}
	f.b = newBackend(st, backendConfig{WorkerPRs: func(string) (conductor.PROpener, error) { return f.prs, nil }})
	s, err := api.NewServer(f.b, api.ServerConfig{Token: conductorToken, MachineAuth: f.b.machineAuth})
	if err != nil {
		t.Fatal(err)
	}
	f.ts = httptest.NewServer(f.wire.wrap(s.Handler()))
	t.Cleanup(f.ts.Close)
	f.forRun()
	f.tokenFile = filepath.Join(t.TempDir(), "conductor.token")
	if err := os.WriteFile(f.tokenFile, []byte(conductorToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// startWorker runs machine as a worker of the conductor, its agents played
// by rt and with the MCP connectors named, until the test ends.
func (f *flow) startWorker(ctx context.Context, machine string, rt runtime.Runtime, connectors ...string) {
	wctx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	claudeDir := f.t.TempDir()
	if s, ok := f.servers[machine]; ok {
		if err := os.WriteFile(filepath.Join(claudeDir, mcpConfigFile), []byte(`{"mcpServers":`+s+`}`), 0o600); err != nil {
			f.t.Fatal(err)
		}
	}
	getenv := func(k string) string {
		if k == "CLAUDE_CONFIG_DIR" {
			return claudeDir
		}
		return os.Getenv(k)
	}
	go func() {
		done <- runBuildWorker(wctx, cli.WorkerRunOptions{Conductor: f.ts.URL, Name: machine, Slots: 1, Repos: []string{"acme/web"},
			Connectors: connectors, Poll: 20 * time.Millisecond, Home: f.t.TempDir(), TokenFile: f.tokenFile}, rt, "afm", getenv, nil)
	}()
	f.t.Cleanup(func() {
		stop()
		<-done
	})
}

// forRun sets the run's workers, its reviews needing the connectors named.
func (f *flow) forRun(reviewConnectors ...string) {
	r := flowRun(f, workerproto.BuilderSpec{})
	r.ReviewConnectors = reviewConnectors
	f.rw = f.b.desk().ForRun(r)
}

// flowRun is the run's part in worker builds, its builders given spec.
func flowRun(f *flow, spec workerproto.BuilderSpec) conductor.Run {
	return conductor.Run{ID: f.run.ID, Repo: "acme/web", Remote: f.remote, Base: "main",
		Branch:  func(t tracker.Ticket) string { return "afm/" + strings.ToLower(t.Key) },
		Brief:   func(t tracker.Ticket) string { return "Build " + t.Key + "." },
		Checks:  []workerproto.CheckSpec{{Name: "make test", Command: "test -f widgets.txt"}},
		Gate:    workerproto.GateSpec{MaxRounds: 1, CheckTimeout: time.Minute},
		Builder: spec}
}

type flowBuilt struct {
	pr  github.PR
	err error
}

// build builds DEV-7 on machine through the conductor's desk.
func (f *flow) build(ctx context.Context, machine string) <-chan flowBuilt {
	out := make(chan flowBuilt, 1)
	go func() {
		pr, err := f.rw.Build(ctx, machine, tracker.Ticket{Key: "DEV-7", Title: "Show the widgets",
			Description: "## Acceptance criteria\n\n* It shows the widgets\n"})
		out <- flowBuilt{pr, err}
	}()
	return out
}

// leaseOf is machine's live lease on DEV-7, once it holds one.
func (f *flow) leaseOf(ctx context.Context, machine string) store.MachineLease {
	f.t.Helper()
	for {
		l, err := f.st.LiveMachineLease(ctx, "DEV-7")
		if err == nil {
			if m, err := f.st.GetMachine(ctx, l.MachineID); err == nil && m.Name == machine {
				return l
			}
		}
		select {
		case <-ctx.Done():
			f.t.Fatalf("%s never held DEV-7", machine)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// quietClaude's builder writes its file and reports done; its QA and
// reviewer find nothing. With hold set, the builder's turn waits for hold
// to close or for the turn to be stopped, which it tells stopped.
type quietClaude struct {
	file    string
	hold    chan struct{}
	started chan struct{}
	stopped chan error

	mu sync.Mutex
	// reviewerServers are the MCP servers each reviewer turn held, and
	// reviewerHook what its write hook answered.
	reviewerServers [][]string
	reviewerHook    []string
}

// review records the reviewer's MCP servers and what afm's hook says to
// its writing a file, and finds nothing.
func (q *quietClaude) review(ctx context.Context, r runtime.Request) (runtime.Result, error) {
	names, err := mcpServerNames(r)
	if err != nil {
		return runtime.Result{}, err
	}
	write := map[string]any{"tool_name": "Write", "cwd": r.Dir, "tool_input": map[string]string{"file_path": filepath.Join(r.Dir, "fix.go")}}
	out, err := runHook(ctx, r, "PreToolUse", write)
	if err != nil {
		return runtime.Result{}, err
	}
	q.mu.Lock()
	q.reviewerServers = append(q.reviewerServers, names)
	q.reviewerHook = append(q.reviewerHook, out)
	q.mu.Unlock()
	return runtime.Result{Text: "Reviewed.\n\n```afm-review\n{\"findings\": []}\n```"}, nil
}

func (q *quietClaude) Name() string                       { return "claude" }
func (q *quietClaude) Capabilities() []runtime.Capability { return nil }
func (q *quietClaude) Start(ctx context.Context, r runtime.Request) (runtime.Result, error) {
	return q.turn(ctx, r)
}
func (q *quietClaude) Resume(ctx context.Context, r runtime.Request) (runtime.Result, error) {
	return q.turn(ctx, r)
}

func (q *quietClaude) turn(ctx context.Context, r runtime.Request) (runtime.Result, error) {
	switch r.Agent.Role {
	case hub.RoleQA:
		return runtime.Result{Text: "Tested.\n\n```afm-qa\n{\"findings\": []}\n```"}, nil
	case hub.RoleReviewer:
		return q.review(ctx, r)
	}
	for _, name := range []string{q.file, "widgets.txt"} {
		if err := os.WriteFile(filepath.Join(r.Dir, name), []byte("built\n"), 0o600); err != nil {
			return runtime.Result{}, fmt.Errorf("write %s: %w", name, err)
		}
	}
	if err := commitAs(ctx, r.Dir, "feat(widgets): DEV-7 build "+q.file, q.file, "widgets.txt"); err != nil {
		return runtime.Result{}, err
	}
	if q.hold != nil {
		close(q.started)
		select {
		case <-q.hold:
		case <-ctx.Done():
			q.stopped <- ctx.Err()
			return runtime.Result{}, fmt.Errorf("the turn was stopped: %w", ctx.Err())
		}
	}
	return runtime.Result{SessionID: "s-" + q.file, Report: &runtime.Report{Status: "done", Summary: "built " + q.file}}, nil
}

// commitAs commits files in dir as a builder does: afm pushes only what
// its builder committed.
func commitAs(ctx context.Context, dir, msg string, files ...string) error {
	for _, args := range [][]string{append([]string{"add", "--"}, files...), {"commit", "-q", "--allow-empty", "-m", msg}} {
		if out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %w: %s", args, err, out)
		}
	}
	return nil
}

// bearer is the conductor's API token as a worker presents it.
type bearer string

func (b bearer) Authorization(context.Context) (string, error) { return "Bearer " + string(b), nil }
