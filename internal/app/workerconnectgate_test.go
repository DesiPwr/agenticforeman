package app

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// connect joins cat to the flow's conductor over the link, as afm worker
// connect does, its agents played by rt.
func (f *flow) connect(ctx context.Context, rt *quietClaude) {
	f.t.Helper()
	dir := f.t.TempDir()
	so := cli.ServeOptions{Store: dir + "/afm.db", Version: "v1", WorkersAddr: "127.0.0.1:0"}
	watch := startFleet(ctx, so, f.st, f.b.desk(), discard())
	cl, err := startConductorLink(ctx, so, f.st, discard(), linkDeps{next: api.MachineHandler(fleetAPI(watch, f.st), f.b, provedMachine, nil)})
	if err != nil {
		f.t.Fatal(err)
	}
	home := f.t.TempDir()
	id, err := workerIdentity(home)
	if err != nil {
		f.t.Fatal(err)
	}
	m, err := f.st.CreateMachine(ctx, store.Machine{Name: "cat", Fingerprint: id, State: store.MachineApproved,
		SlotsOffered: 1, SlotsAllowed: 1, ReposOffered: []string{"acme/web"}, ReposAllowed: []string{"acme/web"}})
	if err != nil {
		f.t.Fatal(err)
	}
	o := cli.WorkerConnectOptions{Name: "cat", Conductors: cl.addrs, Fingerprint: cl.fingerprint, Version: "v1",
		Every: 20 * time.Millisecond, CheckInEvery: 200 * time.Millisecond, Repos: []link.Repo{{Name: "acme/web", Remote: f.remote}}}
	wctx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- runWorker(wctx, o, home, discard(), quietWorkerDeps(rt)) }()
	f.t.Cleanup(func() {
		stop()
		<-done
	})
	waitForState(ctx, f.t, f.st, m.ID, store.MachineOnline)
}

func (f *flow) kinds(ctx context.Context) []string {
	f.t.Helper()
	evs, err := f.st.ListEvents(ctx, f.run.ID, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}

// A ticket built by a connected worker passes the run's checks, QA and the
// reviewer before its pull request opens, its agents reaching the
// conductor's hub and hooks over the link.
func TestAConnectedWorkersBuildPassesTheReviewGate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	f := newFlow(ctx, t)
	rt := &quietClaude{file: "cat.txt"}
	f.connect(ctx, rt)
	if b := <-f.build(ctx, "cat"); b.err != nil {
		t.Fatalf("Build: %v", b.err)
	}
	kinds := f.kinds(ctx)
	for _, want := range []string{"qa_findings", "review_findings"} {
		if !slices.Contains(kinds, want) {
			t.Errorf("no %s recorded on the conductor: %v", want, kinds)
		}
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.reviewerHook) == 0 || !strings.Contains(rt.reviewerHook[0], "never changes files") {
		t.Errorf("the reviewer's write hook answered %v; want it denied over the link", rt.reviewerHook)
	}
}

// A connected worker's build whose check fails is stalled: no pull request.
func TestAConnectedWorkersBuildFailingACheckOpensNoPullRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	f := newFlow(ctx, t)
	f.rw = f.b.desk().ForRun(conductorRun(f, []workerproto.CheckSpec{{Name: "make test", Command: "exit 3"}}))
	f.connect(ctx, &quietClaude{file: "cat.txt"})
	b := <-f.build(ctx, "cat")
	if b.err == nil || !strings.Contains(b.err.Error(), "make test") || !strings.Contains(b.err.Error(), "stalled") {
		t.Errorf("Build = %v; want it stalled naming the failing check", b.err)
	}
	if f.prs.count() != 0 {
		t.Errorf("%d pull requests opened; want none", f.prs.count())
	}
}

// A connected worker that cannot bring a ticket's stack up as the conductor
// would refuses it rather than build and pass it without the stack's checks.
func TestAConnectedWorkerWithoutTheStacksImageRefusesTheTicket(t *testing.T) {
	w := stubbedBuilder(t, "acme/web", remoteWithMain(t), editor{})
	w.cfg.Docker = noImages{}
	g := workerproto.WorkGrant{Lease: "L1", Ticket: workerproto.Ticket{Key: "DEV-7"},
		Plan:  workerproto.PlanPart{Repo: "acme/web", Base: "main", Branch: "afm/dev-7"},
		Stack: &workerproto.StackSpec{Files: []string{"compose.yaml"}, RunnerImage: "runner:1", Checks: []string{"make e2e"}}}
	r := w.run(context.Background(), g)
	if r.Outcome != workerproto.OutcomeRefused || !strings.Contains(r.Why, "runner:1") {
		t.Errorf("run = %+v; want it refused, naming the image", r)
	}
	if _, err := os.Stat(w.cfg.Home + "/work"); err == nil {
		t.Error("a worktree was made for a refused ticket")
	}
}
