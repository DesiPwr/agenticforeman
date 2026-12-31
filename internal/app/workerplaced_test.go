package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/link"
	agentrt "github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/worker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// linkedAgent is a builder on a connected worker that, before it writes
// its file, makes the calls an agent makes to the conductor: a hub call
// and a hook, each under the build's lease and over the worker's link.
type linkedAgent struct {
	c    *worker.Client
	st   *store.Store
	mu   sync.Mutex
	errs []error
}

func (a *linkedAgent) Name() string                       { return "linked" }
func (a *linkedAgent) Capabilities() []agentrt.Capability { return nil }
func (a *linkedAgent) Resume(ctx context.Context, req agentrt.Request) (agentrt.Result, error) {
	return a.Start(ctx, req)
}

func (a *linkedAgent) Start(ctx context.Context, req agentrt.Request) (agentrt.Result, error) {
	l, err := a.st.LiveMachineLease(ctx, req.Agent.Ticket)
	if err != nil {
		return agentrt.Result{}, fmt.Errorf("the ticket's lease: %w", err)
	}
	lease := l.ID
	_, herr := a.c.Hub(ctx, lease, hub.RoleBuilder, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	_, kerr := a.c.Hook(ctx, &workerproto.HookCall{Lease: lease, Role: hub.RoleBuilder, Event: hub.HookPreToolUse, Root: req.Dir,
		Input: `{"tool_name":"Read","tool_input":{"file_path":"README.md"}}`})
	a.mu.Lock()
	for what, err := range map[string]error{"hub": herr, "hook": kerr} {
		if err != nil {
			a.errs = append(a.errs, fmt.Errorf("%s: %w", what, err))
		}
	}
	a.mu.Unlock()
	return writer{}.Start(ctx, req)
}

func (a *linkedAgent) failures() []error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.errs
}

// noCredential is a worker's agent's credential over the link, where the
// link's key, not a token, says which machine it is.
type noCredential struct{}

func (noCredential) Authorization(context.Context) (string, error) { return "", nil }

// A ticket a run placed on a worker once never reached it, as the run
// queued the grant at one desk and afm worker connect asked another over
// the link. With the conductor side wired as serve wires it and a worker
// connected as afm worker connect connects, a ticket placed through the
// run's Workers reaches the worker, its events and result reach the run,
// its agents' calls are answered over the link, and the conductor opens
// the pull request.
func TestATicketARunPlacesOnAConnectedWorkerIsBuiltThere(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), waitLimit)
	defer cancel()
	dir := t.TempDir()
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@x", "GIT_COMMITTER_NAME": "t",
		"GIT_COMMITTER_EMAIL": "t@x", "GIT_CONFIG_NOSYSTEM": "1"} {
		t.Setenv(k, v)
	}
	st, err := store.Open(ctx, filepath.Join(dir, "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	remote := remoteWithMain(t)
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-104", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: run.ID, Key: "DEV-12", State: scheduler.StateBuilding}); err != nil {
		t.Fatal(err)
	}

	// The conductor, as serve wires it.
	serveLog := &lockedBuffer{}
	log := slog.New(slog.NewTextHandler(serveLog, nil))
	prs := &prsOpened{}
	so := cli.ServeOptions{Store: filepath.Join(dir, "afm.db"), Version: "v1", WorkersAddr: "127.0.0.1:0"}
	b := newBackend(st, backendConfig{StorePath: so.Store, Version: so.Version, Log: log,
		WorkerPRs: func(string) (conductor.PROpener, error) { return prs, nil }})
	defer b.Close()
	cfg := api.ServerConfig{MachineAuth: b.machineAuth}
	_, stopLink, err := workerSides(ctx, b, so, st, &cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	defer stopLink()
	cl, ok := cfg.WorkerLinks.(*conductorLink)
	if !ok {
		t.Fatalf("serve's worker links are %T", cfg.WorkerLinks)
	}

	// The worker, as afm worker connect runs it, approved for o/api.
	home := t.TempDir()
	id, err := workerIdentity(home)
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", Fingerprint: id, State: store.MachineApproved,
		SlotsOffered: 1, SlotsAllowed: 1, ReposOffered: []string{"o/api"}, ReposAllowed: []string{"o/api"}})
	if err != nil {
		t.Fatal(err)
	}
	o := cli.WorkerConnectOptions{Name: "ann-mbp", Conductors: cl.addrs, Fingerprint: cl.fingerprint, Version: "v1",
		Every: 20 * time.Millisecond, CheckInEvery: 200 * time.Millisecond, Repos: []link.Repo{{Name: "o/api", Remote: remote}}}
	d, err := workerDialer(o, home, discard())
	if err != nil {
		t.Fatal(err)
	}
	agent := &linkedAgent{st: st, c: worker.NewClient("https://conductor", "ann-mbp", noCredential{}, d.HTTPClient())}
	workerLog := &lockedBuffer{}
	go func() {
		_ = runWorker(ctx, o, home, slog.New(slog.NewTextHandler(workerLog, nil)), quietWorkerDeps(agent))
	}()
	waitForState(ctx, t, st, m.ID, store.MachineOnline)

	// The run places DEV-12 on the worker through its Workers.
	rw := b.desk().ForRun(conductor.Run{ID: run.ID, Repo: "o/api", Remote: remote, Base: "main"})
	pr, err := rw.BuildOrdered(ctx, "ann-mbp", tracker.Ticket{Key: "DEV-12", Title: "Widgets"}, scheduler.WorkOrder{})
	if err != nil {
		t.Fatalf("the build on the worker: %v\nserve.log:\n%s\nworker log:\n%s", err, serveLog, workerLog)
	}
	if pr.Number == 0 || prs.count() != 1 {
		t.Errorf("pull request %+v, %d opened; want the conductor to open one", pr, prs.count())
	}
	assertWorkerLogs(t, serveLog.String(), workerLog.String(), agent)
	assertWorkerEvents(ctx, t, st, run.ID)
}

// assertWorkerLogs checks serve.log has each grant's hand-off and the
// worker taking it, the worker built it, and every call it and its agent
// made to the conductor got through.
func assertWorkerLogs(t *testing.T, serveLog, workerLog string, agent *linkedAgent) {
	t.Helper()
	for _, line := range []string{"a ticket is handed to a worker", "a worker takes its grant"} {
		if !strings.Contains(serveLog, line) {
			t.Errorf("serve.log lacks %q:\n%s", line, serveLog)
		}
	}
	if !strings.Contains(workerLog, "building a ticket the conductor granted") {
		t.Errorf("the worker never built its grant:\n%s", workerLog)
	}
	for _, err := range agent.failures() {
		t.Errorf("an agent's call over the link failed: %v", err)
	}
	// A heartbeat is sent again at the next interval, so one that times out
	// on a loaded machine loses nothing; any other call that failed did.
	for _, line := range strings.Split(workerLog, "\n") {
		if strings.Contains(line, "could not") && !strings.Contains(line, "could not check in with the conductor") {
			t.Errorf("the worker could not reach the conductor for a call: %s\nworker log:\n%s", line, workerLog)
		}
	}
}

// assertWorkerEvents checks the worker's build reached the run's record:
// its start, its push and its result, done.
func assertWorkerEvents(ctx context.Context, t *testing.T, st *store.Store, run int64) {
	t.Helper()
	evs, err := st.ListEvents(ctx, run, 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, e := range evs {
		if e.Subject == "DEV-12" {
			seen[e.Kind] = e.Body
		}
	}
	for _, kind := range []string{conductor.EventGranted, conductor.EventStarted, conductor.EventPushed, conductor.EventResult, conductor.EventPROpened} {
		if _, ok := seen[kind]; !ok {
			t.Errorf("the run's record lacks %s; it has %v", kind, keysOf(seen))
		}
	}
	var res struct{ Outcome string }
	if err := json.Unmarshal([]byte(seen[conductor.EventResult]), &res); err != nil || res.Outcome != workerproto.OutcomeDone {
		t.Errorf("the worker's result %q; want done", seen[conductor.EventResult])
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
