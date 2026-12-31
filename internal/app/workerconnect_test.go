package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/link"
	agentrt "github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

func TestAWorkerConnectsToItsConductorAndReportsItsLink(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	cl, err := startConductorLink(ctx, cli.ServeOptions{Store: filepath.Join(dir, "afm.db"), Version: "v1", WorkersAddr: "127.0.0.1:0"}, st, discard(), linkDeps{})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	o := cli.WorkerConnectOptions{Name: "ann-mbp", Conductors: cl.addrs, Fingerprint: cl.fingerprint, Version: "v1", Every: 20 * time.Millisecond}
	k, w, _, err := workerKeeper(o, home, discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if w.Root != filepath.Join(home, ".afm", "warm") {
		t.Errorf("warm-up folder %s", w.Root)
	}
	// Not approved yet: the conductor refuses its key.
	if _, err := k.Once(ctx); err == nil {
		t.Fatal("a machine nobody approved was let in")
	}
	id, err := workerIdentity(home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", Fingerprint: id, State: store.MachineApproved}); err != nil {
		t.Fatal(err)
	}
	go k.Run(ctx)
	l := waitForLink(ctx, t, cl, "ann-mbp")
	if l.Route != cl.addrs[0] || l.Why == "" || l.AFMVersion != "v1" {
		t.Fatalf("link %+v", l)
	}
}

// quietWorkerDeps are a connected worker's readings fixed and its plan
// probe reading nothing, so a test runs no claude, with its builders on
// rt.
func quietWorkerDeps(rt agentrt.Runtime) workerDeps {
	r := reading(&workerMachine{m: capacity.Machine{FreeMemory: 16 * gib, CPUIdle: 80}}, &fakeProcs{cpu: 10})
	r.sample, r.stackPeak = nil, nil
	probe := func(context.Context) (claudecli.Probe, error) {
		return claudecli.Probe{}, errors.New("no claude in this test")
	}
	return workerDeps{reading: r, probe: probe, rt: rt}
}

// A connected worker checks in over the link, its key naming it, so the
// conductor's watch sees it online; when it stops it says so, and the
// watch marks it offline at once.
func TestAConnectedWorkerChecksInAndSaysWhenItStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	so := cli.ServeOptions{Store: filepath.Join(dir, "afm.db"), Version: "v1", WorkersAddr: "127.0.0.1:0"}
	b := newBackend(st, backendConfig{})
	watch := startFleet(ctx, so, st, b.desk(), discard())
	cl, err := startConductorLink(ctx, so, st, discard(), linkDeps{next: api.MachineHandler(fleetAPI(watch, st), b, provedMachine, nil)})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	id, err := workerIdentity(home)
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", Fingerprint: id, State: store.MachineApproved})
	if err != nil {
		t.Fatal(err)
	}
	// The check-in interval also limits each call to the watch, saying it
	// stops included: at 200ms a loaded CI runner cut that call off, and the
	// watch saw the worker offline only at its timeout, minutes on. The
	// worker checks in once as it starts, so a long interval costs nothing,
	// and one well under waitLimit still leaves room to check in again.
	o := cli.WorkerConnectOptions{Name: "ann-mbp", Conductors: cl.addrs, Fingerprint: cl.fingerprint, Version: "v1",
		Every: 20 * time.Millisecond, CheckInEvery: 15 * time.Second}
	wctx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- runWorker(wctx, o, home, discard(), quietWorkerDeps(nil)) }()
	waitForState(ctx, t, st, m.ID, store.MachineOnline)
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waitForState(ctx, t, st, m.ID, store.MachineOffline)
}

// writer is a builder that writes one file for its ticket.
type writer struct{}

func (writer) Name() string                       { return "writer" }
func (writer) Capabilities() []agentrt.Capability { return nil }
func (writer) Resume(ctx context.Context, req agentrt.Request) (agentrt.Result, error) {
	return writer{}.Start(ctx, req)
}

func (writer) Start(ctx context.Context, req agentrt.Request) (agentrt.Result, error) {
	name := req.Agent.Ticket + ".txt"
	if err := os.WriteFile(filepath.Join(req.Dir, name), []byte(req.Prompt), 0o600); err != nil {
		return agentrt.Result{}, err //nolint:wrapcheck // a test double
	}
	return doneReport, commitAs(ctx, req.Dir, "feat(api): DEV-12 widgets", name)
}

// A ticket the conductor's desk hands to a connected worker is built there
// over the link: the worker takes it from the desk, builds it in a
// worktree of its warm clone, pushes the branch and reports done.
func TestAConnectedWorkerBuildsTheTicketItIsHanded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	bare, seed := filepath.Join(dir, "api.git"), filepath.Join(dir, "seed")
	gitIn(t, dir, "init", "-q", "--bare", "-b", "main", bare)
	gitIn(t, dir, "clone", "-q", bare, seed)
	gitIn(t, seed, "commit", "-q", "--allow-empty", "-m", "start")
	gitIn(t, seed, "push", "-q", "origin", "HEAD:refs/heads/main")
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-104", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	so := cli.ServeOptions{Store: filepath.Join(dir, "afm.db"), Version: "v1", WorkersAddr: "127.0.0.1:0"}
	b := newBackend(st, backendConfig{})
	desk := b.desk()
	watch := startFleet(ctx, so, st, desk, discard())
	cl, err := startConductorLink(ctx, so, st, discard(), linkDeps{next: api.MachineHandler(fleetAPI(watch, st), b, provedMachine, nil)})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@x")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@x")
	id, err := workerIdentity(home)
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", Fingerprint: id, State: store.MachineApproved})
	if err != nil {
		t.Fatal(err)
	}
	o := cli.WorkerConnectOptions{Name: "ann-mbp", Conductors: cl.addrs, Fingerprint: cl.fingerprint, Version: "v1",
		Every: 20 * time.Millisecond, CheckInEvery: 200 * time.Millisecond, Repos: []link.Repo{{Name: "o/api", Remote: bare}}}
	go func() { _ = runWorker(ctx, o, home, discard(), quietWorkerDeps(writer{})) }()
	waitForState(ctx, t, st, m.ID, store.MachineOnline)
	res, err := desk.Hand(ctx, "ann-mbp", workerproto.WorkGrant{Run: run.ID, Ticket: workerproto.Ticket{Key: "DEV-12", Title: "Widgets"},
		Plan: workerproto.PlanPart{Repo: "o/api", Base: "main", Branch: "afm/dev-12"}})
	if err != nil || res.Outcome != workerproto.OutcomeDone {
		t.Fatalf("hand = %+v %v; want done", res, err)
	}
	out, err := exec.CommandContext(ctx, "git", "-C", bare, "show", "afm/dev-12:DEV-12.txt").Output()
	if err != nil || !strings.Contains(string(out), "Build DEV-12: Widgets") {
		t.Errorf("the pushed branch holds %q %v; want the builder's file", out, err)
	}
}

// A Mac's worker watches for sleep; elsewhere the timeout covers it.
func TestASleepWatchRunsOnAMacOnly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if sleepWatch(ctx, "linux") != nil {
		t.Error("a sleep watch on linux")
	}
	if sleepWatch(ctx, "darwin") == nil {
		t.Error("no sleep watch on a Mac")
	}
}

// waitForState waits until machine id is in state, failing only past
// waitLimit, a backstop far above any real wait.
func waitForState(ctx context.Context, t *testing.T, st *store.Store, id int64, state string) {
	t.Helper()
	for deadline := time.Now().Add(waitLimit); ; time.Sleep(20 * time.Millisecond) {
		m, err := st.GetMachine(ctx, id)
		if err == nil && m.State == state {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the machine never became %s: %+v %v", state, m, err)
		}
	}
}

// A worker that afm worker connect runs sends its resources to the
// conductor over its link, with no other credential, and the
// conductor keeps them as that machine's report.
func TestAConnectedWorkerReportsItsResourcesOverTheLink(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newBackendFixture(t)
	dir := t.TempDir()
	cl, err := startConductorLink(ctx, cli.ServeOptions{Store: filepath.Join(dir, "afm.db"), Version: "v1", WorkersAddr: "127.0.0.1:0"}, f.st, discard(),
		linkDeps{resources: f.b.ReportResources})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	id, err := workerIdentity(home)
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", Fingerprint: id, State: store.MachineApproved, Servers: []string{store.AllServers}})
	if err != nil {
		t.Fatal(err)
	}
	o := cli.WorkerConnectOptions{Name: "ann-mbp", Conductors: cl.addrs, Fingerprint: cl.fingerprint, Version: "v1", Every: 20 * time.Millisecond}
	done := make(chan error, 1)
	// This machine's own readings, as afm worker connect takes them, but no
	// live `claude -p /usage`: the first report waits for the plan probe,
	// and the real CLI's time made this test fail (CLAUDE.md: fake the CLI).
	deps := workerConnectDeps(discard())
	deps.probe = func(context.Context) (claudecli.Probe, error) {
		return claudecli.Probe{}, errors.New("no claude in this test")
	}
	go func() { done <- runWorker(ctx, o, home, discard(), deps) }()
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		r, ok, err := latestReport(ctx, f.st, m)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			if r.Machine != "ann-mbp" || r.CPUs == 0 || r.MemoryTotalMB == 0 {
				t.Fatalf("report %+v does not hold this machine's figures", r)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the connected worker never reported its resources")
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("the worker stopped with %v", err)
	}
}

// A connected worker's plan usage is its own `claude -p /usage` reading,
// through the probe the conductor uses: at 85% it reaches the
// conductor and placement rules the worker out for it; at 40% it does not.
// claude here is a stand-in on PATH printing the figure; the machine's
// other figures are fixed and roomy so only plan usage decides.
func TestAConnectedWorkersPlanUsageReachesPlacement(t *testing.T) {
	for _, tt := range []struct {
		pct     int
		usage   float64
		ruleOut bool
	}{
		{85, 0.85, true},
		{40, 0.40, false},
	} {
		t.Run(fmt.Sprintf("%d percent", tt.pct), func(t *testing.T) {
			fakeClaudeUsage(t, tt.pct)
			c := connectedCandidate(t)
			if c.Usage != tt.usage {
				t.Fatalf("the conductor has usage %v for the worker; want its claude reading %v", c.Usage, tt.usage)
			}
			_, ranked, _ := scheduler.Score(time.Now(), scheduler.Need{Repo: "o/r", Expected: time.Minute}, []scheduler.Candidate{c})
			out := ranked[0].Out
			if ruled := strings.Contains(out, "plan usage"); ruled != tt.ruleOut {
				t.Errorf("at %d%% placement says %q; want ruled out for plan usage: %v", tt.pct, out, tt.ruleOut)
			}
			if !tt.ruleOut && out != "" {
				t.Errorf("at %d%% the worker is ruled out: %q", tt.pct, out)
			}
		})
	}
}

// fakeClaudeUsage puts a claude on PATH whose /usage says pct% used.
func fakeClaudeUsage(t *testing.T, pct int) {
	t.Helper()
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$2\" = /usage ]; then echo 'Current week (all models): %d%% used'; exit 0; fi\nexit 1\n", pct)
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil { //nolint:gosec // G306: it must run
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// connectedCandidate runs an online worker with afm worker connect's own
// reports and probe, waits for its first report on the conductor, and
// returns it as placement weighs it.
func connectedCandidate(t *testing.T) scheduler.Candidate {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newBackendFixture(t)
	cl, err := startConductorLink(ctx, cli.ServeOptions{Store: filepath.Join(t.TempDir(), "afm.db"), Version: "v1", WorkersAddr: "127.0.0.1:0"}, f.st,
		discard(), linkDeps{resources: f.b.ReportResources})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	id, err := workerIdentity(home)
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", Fingerprint: id, State: store.MachineOnline, Servers: []string{store.AllServers},
		SlotsAllowed: 2})
	if err != nil {
		t.Fatal(err)
	}
	deps := workerConnectDeps(discard())
	deps.reading = reading(&workerMachine{m: capacity.Machine{FreeMemory: 16 * gib, CPUIdle: 80}}, &fakeProcs{cpu: 10})
	// As systemReading, the machine alone: plan usage must come from the probe.
	deps.reading.sample, deps.reading.stackPeak = nil, nil
	o := cli.WorkerConnectOptions{Name: "ann-mbp", Conductors: cl.addrs, Fingerprint: cl.fingerprint, Version: "v1", Every: 20 * time.Millisecond}
	done := make(chan error, 1)
	go func() { done <- runWorker(ctx, o, home, discard(), deps) }()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, ok, err := latestReport(ctx, f.st, m); err != nil {
			t.Fatal(err)
		} else if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the connected worker never reported its resources")
		}
	}
	pool := machinePool{st: f.st, repo: "o/r", server: unnamedServer}
	_, cands, err := pool.Candidates(ctx, tracker.Ticket{Key: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cands {
		if c.Machine == "ann-mbp" {
			return c
		}
	}
	t.Fatalf("ann-mbp is not a candidate: %+v", cands)
	return scheduler.Candidate{}
}

// waitForLink waits until machine has a route, why it uses it, and may
// work. The link server saves the route before the history entry holding
// its why, so a link read between the two has a route and no why yet.
func waitForLink(ctx context.Context, t *testing.T, cl *conductorLink, machine string) link.Link {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		l, err := cl.Link(ctx, machine)
		if err == nil && l.Route != "" && l.Why != "" && l.Work {
			return l
		}
		if time.Now().After(deadline) {
			t.Fatalf("the worker never reported its link: %+v %v", l, err)
		}
	}
}

// workerIdentity is the fingerprint of the worker key in home.
func workerIdentity(home string) (string, error) {
	id, err := link.LoadOrCreate(filepath.Join(home, ".afm", "link", "worker.key"))
	if err != nil {
		return "", err
	}
	return id.Fingerprint(), nil
}

func TestAWorkerUpdatesOnlyWithAReleaseSource(t *testing.T) {
	u, err := workerUpdate(cli.WorkerConnectOptions{}, t.TempDir())
	if err != nil || u != nil {
		t.Fatalf("no GitHub repo gave an updater: %v", err)
	}
	u, err = workerUpdate(cli.WorkerConnectOptions{GitHubRepo: "o/afm", AFMRepo: t.TempDir(), Remote: "origin"}, t.TempDir())
	if err != nil || u == nil {
		t.Fatalf("a GitHub repo gave no updater: %v", err)
	}
	cfg := workerUpdaterConfig(cli.WorkerConnectOptions{GitHubRepo: "o/afm", AFMRepo: "/afm", Remote: "origin", AFMGHUser: "me"}, "/home")
	if cfg.GHUser != "me" || cfg.GitHubRepo != "o/afm" || cfg.InstallPath != "/home/.afm/bin/afm" || !cfg.NoUI {
		t.Errorf("updater config %+v, want the afm gh account for reading afm's repo", cfg)
	}
	if conductorPort([]string{"bad", "10.0.0.1:7443"}) != 7443 || conductorPort(nil) != 0 {
		t.Error("conductorPort")
	}
	if len(localHosts()) == 0 {
		t.Error("no local hosts")
	}
}
