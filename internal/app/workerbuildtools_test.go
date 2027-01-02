package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/toolallow"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

var grantedSpec = workerproto.BuilderSpec{
	Allow: []string{"Bash(uv *)"},
	Tools: []string{"mcp__pg__query", "Bash(psql --version)"},
	Deny:  []string{"Bash(make apply*)"},
}

// flagOf is the value of flag in args, split at commas.
func flagOf(args []string, flag string) []string {
	i := slices.Index(args, flag)
	if i < 0 || i+1 >= len(args) {
		return nil
	}
	return strings.Split(args[i+1], ",")
}

func assertHolds(t *testing.T, who string, args []string, flag string, want ...string) {
	t.Helper()
	got := flagOf(args, flag)
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("the %s's %s = %q; want %s in it", who, flag, got, w)
		}
	}
}

// A worker's builder is given what the conductor's own would be: the run's
// patterns, the pack's builder tools and the repo's deny, which its QA is
// refused too.
func TestWorkerAgentArgsHoldTheRunsCommands(t *testing.T) {
	t.Parallel()
	a, err := workerAgentArgs(workerproto.WorkGrant{Builder: grantedSpec})
	if err != nil {
		t.Fatal(err)
	}
	assertHolds(t, "builder", a.Builder, "--allowedTools", "Bash(uv *)", "mcp__pg__query", "Bash(psql --version)")
	assertHolds(t, "builder", a.Builder, "--disallowedTools", append([]string{"Bash(make apply*)"}, toolallow.BuilderDisallowed...)...)
	assertHolds(t, "QA", a.QA, "--disallowedTools", "Bash(make apply*)")
	if got := flagOf(a.Builder, "--allowedTools"); slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, "Bash(git merge") }) {
		t.Errorf("the builder may merge: %q", got)
	}
}

// The machine checks every pattern itself: a grant cannot widen its builder
// past what any run may add, and a deny it could not apply is not dropped.
func TestWorkerAgentArgsRefuseABadPattern(t *testing.T) {
	t.Parallel()
	for name, s := range map[string]workerproto.BuilderSpec{
		"every command":    {Allow: []string{"Bash(*)"}},
		"git push":         {Allow: []string{"Bash(git push *)"}},
		"a shell":          {Allow: []string{"Bash(sh -c *)"}},
		"not a command":    {Allow: []string{"WebFetch"}},
		"two in one":       {Allow: []string{"Bash(uv *),Bash"}},
		"a writing tool":   {Tools: []string{"mcp__pg__delete_rows"}},
		"every tool":       {Tools: []string{"mcp__pg__*"}},
		"a git tool":       {Tools: []string{"Bash(git fetch *)"}},
		"a bare tool":      {Tools: []string{"Bash"}},
		"an unusable deny": {Deny: []string{"make apply"}},
	} {
		if _, err := workerAgentArgs(workerproto.WorkGrant{Builder: s}); err == nil {
			t.Errorf("%s: %+v was taken; want refused", name, s)
		}
	}
}

// toolsClaude is quietClaude, keeping the flags its builder was given.
type toolsClaude struct {
	quietClaude
	builder chan []string
}

func (c *toolsClaude) Start(ctx context.Context, r runtime.Request) (runtime.Result, error) {
	if r.Agent == runtime.BuilderFor("DEV-7") {
		select {
		case c.builder <- r.Args:
		default:
		}
	}
	return c.quietClaude.Start(ctx, r)
}

// The grant carries the run's commands over the wire to the worker's
// builder.
func TestAWorkersBuilderGetsTheRunsCommands(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	f := newFlow(ctx, t, "ann")
	f.rw = f.b.desk().ForRun(flowRun(f, grantedSpec))
	rt := &toolsClaude{quietClaude: quietClaude{file: "widgets.txt"}, builder: make(chan []string, 1)}
	f.startWorker(ctx, "ann", rt)
	if b := <-f.build(ctx, "ann"); b.err != nil {
		t.Fatal(b.err)
	}
	args := <-rt.builder
	assertHolds(t, "builder", args, "--allowedTools", "Bash(uv *)", "mcp__pg__query")
	assertHolds(t, "builder", args, "--disallowedTools", "Bash(make apply*)", "Bash(git push *)")
}

// A grant with a pattern the worker will not take is refused before any
// agent runs, so the conductor builds the ticket.
func TestAWorkerRefusesAGrantWithABadPattern(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	f := newFlow(ctx, t, "ann")
	f.rw = f.b.desk().ForRun(flowRun(f, workerproto.BuilderSpec{Allow: []string{"Bash(git push *)"}}))
	rt := &toolsClaude{quietClaude: quietClaude{file: "widgets.txt"}, builder: make(chan []string, 1)}
	f.startWorker(ctx, "ann", rt)
	b := <-f.build(ctx, "ann")
	if !errors.Is(b.err, scheduler.ErrWorkerRefused) || !strings.Contains(b.err.Error(), "git push") {
		t.Errorf("build: %v; want it refused, naming the pattern", b.err)
	}
	if len(rt.builder) != 0 {
		t.Error("the builder ran")
	}
}

// What a worker is granted is what the conductor's own build would use, in
// the run's repo and in each other one, by either way of handing it over.
func TestTheRunsCommandsReachEveryGrant(t *testing.T) {
	t.Parallel()
	repo := gitRepo(t, "acme/web", "origin")
	o := cli.RunOptions{Repo: repo, Remote: "origin", GitHubRepo: "acme/web", Base: "main",
		BuilderAllow: grantedSpec.Allow, BuilderTools: grantedSpec.Tools, BuilderDeny: grantedSpec.Deny}
	lo := o
	lo.GitHubRepo, lo.BuilderDeny = "acme/API", []string{"Bash(aws *)"}
	r, err := workerRun(context.Background(), o, pack.Default(), 7, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !equalSpec(r.Builder, grantedSpec) {
		t.Errorf("the run's grant carries %+v; want %+v", r.Builder, grantedSpec)
	}
	specs := builderSpecs(o, []cli.RunOptions{lo})
	d := deskRemote{runRepo: "acme/web", builders: specs}
	if got := d.grant(scheduler.RemoteBuild{Base: "main"}).Builder; !equalSpec(got, grantedSpec) {
		t.Errorf("the handed grant carries %+v; want %+v", got, grantedSpec)
	}
	if got := d.grant(scheduler.RemoteBuild{Base: "main", Repo: "acme/api"}).Builder.Deny; !slices.Equal(got, lo.BuilderDeny) {
		t.Errorf("the other repo's handed grant refuses %q; want %q", got, lo.BuilderDeny)
	}
}

func equalSpec(a, b workerproto.BuilderSpec) bool {
	return slices.Equal(a.Allow, b.Allow) && slices.Equal(a.Tools, b.Tools) && slices.Equal(a.Deny, b.Deny)
}
