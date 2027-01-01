package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// A ticket of a run's other repo is granted to a worker with that repo's
// remote, base and checks, and its pull request opens there; one of a repo
// workers cannot be given is refused, so the conductor builds it.
func TestAWorkerIsGrantedTheTicketsOwnRepo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	web, api := remoteWithMain(t), remoteWithMain(t)
	f := newFlow(ctx, t)
	var opened []string
	f.b = newBackend(f.st, backendConfig{WorkerPRs: func(repo string) (conductor.PROpener, error) {
		opened = append(opened, repo)
		return f.prs, nil
	}})
	if _, err := f.st.CreateMachine(ctx, store.Machine{Name: "dot", State: store.MachineOnline, SlotsOffered: 1, SlotsAllowed: 1,
		ReposOffered: []string{"acme/api"}, ReposAllowed: []string{"acme/api"}}); err != nil {
		t.Fatal(err)
	}
	run := conductorRun(f, []workerproto.CheckSpec{{Name: "web test", Command: "true"}})
	run.Remote = web
	run.Others = map[string]conductor.Run{
		"acme/api": {Repo: "acme/api", Remote: api, Base: "main", Checks: []workerproto.CheckSpec{{Name: "api test", Command: "true"}},
			Branch: func(t tracker.Ticket) string { return "api/" + strings.ToLower(t.Key) }},
		"acme/docs": {Repo: "acme/docs", Unavailable: "no remote"},
	}
	rw := f.b.desk().ForRun(run)

	slots, err := rw.Slots(ctx)
	if err != nil || slots["dot"] != 1 {
		t.Errorf("Slots = %v, %v; want the worker of the other repo counted", slots, err)
	}
	tk := tracker.Ticket{Key: "DEV-7", Title: "Show the widgets"}
	if _, err := rw.BuildOrdered(ctx, "dot", tk, scheduler.WorkOrder{Repo: "acme/docs"}); !errors.Is(err, scheduler.ErrWorkerRefused) {
		t.Errorf("a repo workers cannot be given: %v; want it refused", err)
	}

	built := make(chan error, 1)
	go func() {
		_, err := rw.BuildOrdered(ctx, "dot", tk, scheduler.WorkOrder{Repo: "Acme/API"})
		built <- err
	}()
	g := grantFor(ctx, t, f, "dot", built)
	if g.Plan.Repo != "acme/api" || g.Remote != api || g.Plan.Base != "main" || g.Plan.Branch != "api/dev-7" ||
		len(g.Checks) != 1 || g.Checks[0].Name != "api test" {
		t.Errorf("grant = repo %q remote %q base %q branch %q checks %v; want the other repo's own", g.Plan.Repo, g.Remote,
			g.Plan.Base, g.Plan.Branch, g.Checks)
	}
	head := pushBuilt(t, api, "api/dev-7")
	if err := f.b.desk().Result(ctx, "dot", &workerproto.Result{Lease: g.Lease, Outcome: workerproto.OutcomeDone, Head: head}); err != nil {
		t.Fatal(err)
	}
	if err := <-built; err != nil {
		t.Fatalf("BuildOrdered: %v", err)
	}
	for _, repo := range opened {
		if repo != "acme/api" {
			t.Errorf("GitHub was asked for %s; want acme/api alone", repo)
		}
	}
	if len(opened) == 0 || f.prs.count() != 1 {
		t.Errorf("%d pull requests, asked of %v; want one in acme/api", f.prs.count(), opened)
	}
}

// grantFor takes the grant queued for machine, failing if the build ends first.
func grantFor(ctx context.Context, t *testing.T, f *flow, machine string, built <-chan error) *workerproto.WorkGrant {
	t.Helper()
	for {
		select {
		case err := <-built:
			t.Fatalf("BuildOrdered ended with no grant: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
		g, err := f.b.desk().Work(ctx, machine, &workerproto.WorkRequest{Machine: machine, Slots: 1})
		if err != nil {
			t.Fatal(err)
		}
		if g != nil {
			return g
		}
	}
}

// pushBuilt pushes one commit to branch of remote, as a worker would, and
// returns it.
func pushBuilt(t *testing.T, remote, branch string) string {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "c")
	flowGit(t, filepath.Dir(clone), "clone", "-q", remote, clone)
	flowGit(t, clone, "commit", "-q", "--allow-empty", "-m", "built")
	flowGit(t, clone, "push", "-q", "origin", "HEAD:refs/heads/"+branch)
	return flowGit(t, clone, "rev-parse", "HEAD")
}

// Each of a run's other repos has its own part in worker builds, read from
// its own clone; one with no remote to clone is marked, not given the
// run's.
func TestARunsOtherReposHaveTheirOwnWorkerSettings(t *testing.T) {
	dir, remote := remotedRepo(t)
	o := cli.RunOptions{GitHubRepo: "acme/web", Repo: t.TempDir(), Remote: "origin", Base: "main"}
	lanes := []cli.RunOptions{
		{GitHubRepo: "Acme/Api", Repo: dir, Remote: "origin", Base: "trunk", Checks: []string{"make api"}},
		{GitHubRepo: "acme/docs", Repo: t.TempDir(), Remote: "origin", Base: "main"},
	}
	named := func(string) naming.Shapes { return pack.Default().Git }
	got := workerLanes(context.Background(), o, lanes, pack.Default(), named, 7, nil)
	a := got["acme/api"]
	if a.Repo != "Acme/Api" || a.Remote != remote || a.Base != "trunk" || len(a.Checks) != 1 || a.Checks[0].Name != "make api" || a.Unavailable != "" {
		t.Errorf("acme/api = %+v; want its own remote, base and checks", a)
	}
	if got["acme/docs"].Unavailable == "" {
		t.Errorf("acme/docs = %+v; want it marked as not for workers", got["acme/docs"])
	}
}
