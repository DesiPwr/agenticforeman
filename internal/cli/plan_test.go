package cli

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// planApp is an App whose plan calls reach a server in front of b, run by
// the user naresh.
func planApp(t *testing.T, b *apiBackend) (App, func() string, func() string) {
	t.Helper()
	a, stdout, stderr := apiApp(t, b)
	a.Getenv = func(k string) string {
		if k == "USER" {
			return "naresh"
		}
		return ""
	}
	return a, stdout.String, stderr.String
}

func TestPlanCommandMakesAPlan(t *testing.T) {
	b := &apiBackend{}
	app, stdout, stderr := planApp(t, b)
	code := app.Run(context.Background(), []string{"plan", "--project", "P", "--team", "T", "--github-repo", "o/r", "--model", "opus"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	repo, err := absolute(".")
	if err != nil {
		t.Fatal(err)
	}
	want := PlanOptions{
		Mode: PlanMake, Project: "P", Team: "T", GitHubRepo: "o/r", ReadyState: "Todo", Repo: repo,
		Model: "opus", TimeCap: 20 * time.Minute, UsageMax: 0.8, By: "naresh", Version: "v9",
	}
	got := b.plan
	run := got.Run
	got.Run = nil
	if !reflect.DeepEqual(got, want) {
		t.Errorf("options =\n%+v\nwant\n%+v", got, want)
	}
	// No checks, as afm run sends none: the server gives the repo's own.
	if run == nil || run.Base != "" || run.Remote != "origin" || len(run.Checks) != 0 || run.TimeCap != 90*time.Minute {
		t.Errorf("run options = %+v; want afm run's defaults, so approving starts the run afm run would", run)
	}
	if stdout() != "Plan for run 1\n" {
		t.Errorf("stdout %q", stdout())
	}
	if !slices.Equal(b.seen(), []string{"projects", "plan make P"}) {
		t.Errorf("API calls = %q, want one plan call", b.seen())
	}
}

func TestPlanCommandBuilderAllow(t *testing.T) {
	b := &apiBackend{}
	app, _, stderr := planApp(t, b)
	args := []string{"plan", "--project", "P", "--team", "T", "--github-repo", "o/r", "--builder-allow", "Bash(npm *)", "--builder-allow", "Bash(npx *)"}
	if code := app.Run(context.Background(), args); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	if !slices.Equal(b.plan.BuilderAllow, []string{"Bash(npm *)", "Bash(npx *)"}) {
		t.Errorf("BuilderAllow = %q", b.plan.BuilderAllow)
	}
}

// a --ready-state given is sent as given, so the server plans
// from it even when its pack names another ready state; left out, it is
// not.
func TestPlanSendsAGivenReadyState(t *testing.T) {
	for _, tt := range []struct {
		args  []string
		state string
		given bool
	}{
		{[]string{"--ready-state", "In Progress"}, "In Progress", true},
		{nil, "Todo", false},
	} {
		b := &apiBackend{}
		app, _, stderr := planApp(t, b)
		args := append([]string{"plan", "--project", "P", "--team", "T", "--github-repo", "o/r"}, tt.args...)
		if code := app.Run(context.Background(), args); code != 0 {
			t.Fatalf("exit %d, stderr %q", code, stderr())
		}
		if b.plan.ReadyState != tt.state || b.plan.ReadyStateGiven != tt.given {
			t.Errorf("%v: sent ready state %q, given %v; want %q, %v", tt.args, b.plan.ReadyState, b.plan.ReadyStateGiven, tt.state, tt.given)
		}
	}
}

func TestPlanCommandBase(t *testing.T) {
	b := &apiBackend{}
	app, _, stderr := planApp(t, b)
	args := []string{"plan", "--project", "P", "--team", "T", "--github-repo", "o/r", "--base", "master"}
	if code := app.Run(context.Background(), args); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	if b.plan.Base != "master" {
		t.Errorf("Base = %q, want master", b.plan.Base)
	}
}

func TestPlanCommandPicksTickets(t *testing.T) {
	b := &apiBackend{}
	app, _, stderr := planApp(t, b)
	args := []string{"plan", "--project", "P", "--team", "T", "--github-repo", "o/r", "--ticket", "XY-1", "--ticket", " XY-2 "}
	if code := app.Run(context.Background(), args); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	if !slices.Equal(b.plan.Tickets, []string{"XY-1", "XY-2"}) {
		t.Errorf("Tickets = %q, want [XY-1 XY-2]", b.plan.Tickets)
	}
}

// afm plan --ticket needs no --project: the server takes it from the
// tickets.
func TestPlanCommandPicksTicketsWithNoProject(t *testing.T) {
	b := &apiBackend{}
	app, _, stderr := planApp(t, b)
	args := []string{"plan", "--team", "T", "--github-repo", "o/r", "--ticket", "XY-4573"}
	if code := app.Run(context.Background(), args); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	if b.plan.Project != "" || !slices.Equal(b.plan.Tickets, []string{"XY-4573"}) {
		t.Errorf("sent project %q and tickets %q, want none and [XY-4573]", b.plan.Project, b.plan.Tickets)
	}
}

// A plan carries the run options approving it starts the run with:
// afm run's defaults with the builders and weekly cap given (the base is
// the plan's own, which the server sets over them), or, with
// a kept project, only those given; approve only keeps it from starting.
func TestPlanCommandSendsItsRunOptions(t *testing.T) {
	b := &apiBackend{}
	app, _, stderr := planApp(t, b)
	args := []string{"plan", "--project", "P", "--team", "T", "--github-repo", "o/r", "--builders", "3", "--base", "dev",
		"--weekly-cap", "0.9", "--approve-only"}
	if code := app.Run(context.Background(), args); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	r := b.plan.Run
	if r == nil || r.Builders != 3 || b.plan.Base != "dev" || r.WeeklyCap != 0.9 || r.TimeCap != 90*time.Minute || r.Remote != "origin" || !b.plan.ApproveOnly {
		t.Errorf("run options = %+v, approve only %v; want the flags over afm run's defaults, approve only", r, b.plan.ApproveOnly)
	}
	b = &apiBackend{}
	app, _, stderr = planApp(t, b)
	if code := app.Run(context.Background(), []string{"plan", "--use", "afm", "--builders", "0"}); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	want := RunOptions{ProjectName: "afm"}
	if r := b.plan.Run; r == nil || !reflect.DeepEqual(*r, want) || !slices.Equal(b.plan.RunGiven, []string{"Builders"}) || b.plan.ApproveOnly {
		t.Errorf("kept project's run options = %+v, given %q; want only the project and builders 0 given", r, b.plan.RunGiven)
	}
	b = &apiBackend{}
	app, _, _ = planApp(t, b)
	if code := app.Run(context.Background(), []string{"plan", "--approve", "--project", "P", "--github-repo", "o/r"}); code != 0 || b.plan.Run != nil {
		t.Errorf("afm plan --approve sent run options %+v", b.plan.Run)
	}
}

func TestPlanCommandShowAndApprove(t *testing.T) {
	for _, tc := range []struct {
		flag string
		mode string
	}{{"--show", PlanShow}, {"--approve", PlanApprove}} {
		b := &apiBackend{}
		app, _, stderr := planApp(t, b)
		args := []string{"plan", tc.flag, "--project", "P", "--github-repo", "o/r"}
		if code := app.Run(context.Background(), args); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", tc.flag, code, stderr())
		}
		if got := b.plan; got.Mode != tc.mode || got.Project != "P" || got.GitHubRepo != "o/r" || got.By != "naresh" {
			t.Errorf("%s: options %+v", tc.flag, got)
		}
	}
}

// afm plan --approve takes --with-split or --without-split for a plan that
// proposes a foundation.
func TestPlanApproveTakesTheSplit(t *testing.T) {
	for flag, want := range map[string]string{"--with-split": api.SplitWith, "--without-split": api.SplitWithout} {
		b := &apiBackend{}
		app, _, stderr := planApp(t, b)
		if code := app.Run(context.Background(), []string{"plan", "--approve", flag, "--project", "P", "--github-repo", "o/r"}); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", flag, code, stderr())
		}
		if b.plan.Mode != PlanApprove || b.plan.Split != want {
			t.Errorf("%s: options %+v, want split %q", flag, b.plan, want)
		}
	}
	for _, args := range [][]string{
		{"plan", "--approve", "--with-split", "--without-split", "--project", "P", "--github-repo", "o/r"},
		{"plan", "--show", "--with-split", "--project", "P", "--github-repo", "o/r"},
	} {
		app, _, stderr := planApp(t, &apiBackend{})
		if code := app.Run(context.Background(), args); code != 2 || !strings.Contains(stderr(), "split") {
			t.Errorf("%v: exit %d, stderr %q, want a usage error naming the split", args, code, stderr())
		}
	}
}

func TestPlanCommandErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		err     error
		code    int
		wantErr string
	}{
		{"show and approve", []string{"plan", "--show", "--approve"}, nil, 2, "--show or --approve"},
		{"no project", []string{"plan", "--team", "T", "--github-repo", "o/r"}, nil, 2, "--project"},
		{"no team", []string{"plan", "--project", "P", "--github-repo", "o/r"}, nil, 2, "--team"},
		{"no repo", []string{"plan", "--project", "P", "--team", "T"}, nil, 2, "--github-repo"},
		{"bad flag", []string{"plan", "--bogus"}, nil, 2, "bogus"},
		{"show no project", []string{"plan", "--show"}, nil, 2, "--project"},
		{"approve no project", []string{"plan", "--approve", "--github-repo", "o/r"}, nil, 2, "--project"},
		{"show no repo", []string{"plan", "--show", "--project", "P"}, nil, 2, "--github-repo"},
		{"approve no repo", []string{"plan", "--approve", "--project", "P"}, nil, 2, "--github-repo"},
		{"stray", []string{"plan", "--show", "--project", "P", "--github-repo", "o/r", "x"}, nil, 2, "x"},
		{"show with tickets", []string{"plan", "--show", "--project", "P", "--github-repo", "o/r", "--ticket", "XY-1"}, nil, 2, "--ticket"},
		{"blank ticket", []string{"plan", "--project", "P", "--team", "T", "--github-repo", "o/r", "--ticket", " "}, nil, 2, "--ticket"},
		{"fails", []string{"plan", "--show", "--project", "P", "--github-repo", "o/r"}, errors.New("no plan"), 1, "no plan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &apiBackend{err: tc.err}
			app, _, stderr := planApp(t, b)
			code := app.Run(context.Background(), tc.args)
			if code != tc.code || !strings.Contains(stderr(), tc.wantErr) {
				t.Errorf("exit %d, stderr %q; want %d and %q", code, stderr(), tc.code, tc.wantErr)
			}
			// Only the lookup of a project kept for --github-repo, which
			// could have given what the flags lack.
			if tc.code == 2 && len(sent(b.seen())) > 0 {
				t.Errorf("API called despite bad usage: %q", b.seen())
			}
		})
	}
}

func TestRunAutoApprovePlan(t *testing.T) {
	if got := runWith(t, "--project", "P", "--team", "T", "--github-repo", "o/r", "--auto-approve-plan"); !got.AutoApprovePlan {
		t.Error("AutoApprovePlan not set")
	}
}

func TestRunPicksTickets(t *testing.T) {
	got := runWith(t, "--project", "P", "--team", "T", "--github-repo", "o/r", "--ticket", "XY-1", "--ticket", "XY-2")
	if !slices.Equal(got.Tickets, []string{"XY-1", "XY-2"}) {
		t.Errorf("Tickets = %q, want [XY-1 XY-2]", got.Tickets)
	}
	if runFlagField("ticket") != "Tickets" {
		t.Errorf("--ticket sets %q, want Tickets", runFlagField("ticket"))
	}
}

func TestHelpListsPlan(t *testing.T) {
	app, stdout, _ := appWith()
	app.Run(context.Background(), []string{"help"})
	if !strings.Contains(stdout.String(), "  plan") {
		t.Errorf("help lacks plan:\n%s", stdout.String())
	}
}
