package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fakeLister lists set for every query. q is the first query, the one a
// plan's tickets are listed by; a plan of picked tickets lists the project
// after it, to see whether they are all of it.
type fakeLister struct {
	set   tracker.ReadySet
	q     tracker.Query
	asked int
}

func (f *fakeLister) ListReady(_ context.Context, q tracker.Query) (tracker.ReadySet, error) {
	if f.asked == 0 {
		f.q = q
	}
	f.asked++
	return f.set, nil
}

type scriptedRunner struct{ replies []string }

func (s *scriptedRunner) Start(context.Context, runtime.Request) (runtime.Result, error) {
	if len(s.replies) == 0 {
		return runtime.Result{}, errors.New("no reply scripted")
	}
	r := s.replies[0]
	s.replies = s.replies[1:]
	return runtime.Result{Text: r, Tokens: runtime.Tokens{Output: 10, CostUSD: 0.5}}, nil
}

func openAppStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "afm.db")
	st := seededStore(t, path)
	return st, path
}

const apiSurfaceReply = `{"surfaces": [{"name": "api", "paths": ["api/**"]}], "reason": "BILL-12 adds it"}`

func relReply(rel string) string {
	return `{"choices": {"surface:api": "` + rel + `", "size": "M"}, "reason": "r"}`
}

// planOpts plans repo, made a git repo tracking what is in it, as planning
// reads only the CLAUDE.md files git tracks, with an origin on main.
func planOpts(t *testing.T, repo string) cli.PlanOptions {
	t.Helper()
	return planOptsOn(t, repo, "main")
}

// checkTicketsIn checks a one-repo run placed every ticket in its repo.
func checkTicketsIn(t *testing.T, p plan.Plan, repo string) {
	t.Helper()
	for _, e := range p.Tickets {
		if e.Repo != repo {
			t.Errorf("%s repo = %q, want the run's %s", e.Key, e.Repo, repo)
		}
	}
}

func TestMakePlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	repo := t.TempDir()
	tr := &fakeLister{set: tracker.ReadySet{
		Ready:   []tracker.Ticket{{Key: "BILL-12", Title: "Invoice API"}, {Key: "BILL-13", Title: "Totals"}},
		Blocked: []tracker.Blocked{{Ticket: tracker.Ticket{Key: "BILL-14", Title: "Email"}, By: []string{"BILL-13"}}},
		Held:    []tracker.Held{{Ticket: tracker.Ticket{Key: "BILL-15"}, Reason: tracker.ReasonNoCriteria}},
	}}
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces"), relReply("consumes"), relReply("consumes")}}
	var out bytes.Buffer

	r, p, err := makePlan(ctx, st, planOpts(t, repo), planNames{}, tr, rt, &out)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if !reflect.DeepEqual(tr.q, tracker.Query{Team: "BILL", Project: "Billing", State: "Todo"}) {
		t.Errorf("query = %+v", tr.q)
	}
	if r.State != store.RunPlanned || r.Epic != "Billing" || r.Repo != "o/r" || r.StartedBy != "naresh" || r.Version != "v0.2.0" {
		t.Errorf("run = %+v", r)
	}
	if e, _ := p.Ticket("BILL-14"); !slices.Equal(e.DependsOn, []string{"BILL-13"}) || e.Role != plan.RoleConsumer {
		t.Errorf("BILL-14 = %+v, want a consumer depending on BILL-13", e)
	}
	checkTicketsIn(t, p, "o/r")
	if _, ok := p.Ticket("BILL-15"); ok {
		t.Error("a ticket held for missing criteria was planned")
	}
	if !strings.Contains(out.String(), "waiting for approval") || !strings.Contains(out.String(), "1. BILL-12") {
		t.Errorf("output:\n%s", out.String())
	}
	if sp, err := st.GetPlan(ctx, r.ID); err != nil || sp.Approved() {
		t.Errorf("saved plan %+v, %v", sp, err)
	}
	// Each of the architect's four planning turns counts toward the run.
	want := []store.UsageTotal{{Role: "architect", Turns: 4, Tokens: store.Tokens{Output: 40, CostUSD: 2}}}
	if got, err := st.UsageTotals(ctx, r.ID); err != nil || !slices.Equal(got, want) {
		t.Errorf("usage = %+v, %v; want %+v", got, err, want)
	}
}

// The builder's added patterns are kept on the planned run and shown with
// the plan, so a person approves them with it.
func TestMakePlanKeepsAndShowsTheBuildersPatterns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "BILL-12", Title: "Invoice API"}}}}
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces")}}
	o := planOpts(t, t.TempDir())
	o.BuilderAllow = []string{"Bash(npm *)", "Bash(npx *)"}
	var out bytes.Buffer
	r, _, err := makePlan(ctx, st, o, planNames{}, tr, rt, &out)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if got, _ := st.GetRun(ctx, r.ID); got.BuilderAllow != "Bash(npm *)\nBash(npx *)" {
		t.Errorf("run keeps %q, want the builder's patterns", got.BuilderAllow)
	}
	if !strings.Contains(out.String(), "Builders may also run: Bash(npm *), Bash(npx *)") {
		t.Errorf("plan does not show the builder's patterns:\n%s", out.String())
	}
}

func TestMakePlanFailureStopsTheRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "A-1"}}}}
	_, _, err := makePlan(ctx, st, planOpts(t, t.TempDir()), planNames{}, tr, &scriptedRunner{}, &bytes.Buffer{})
	if err == nil {
		t.Fatal("makePlan with no architect replies = nil error")
	}
	if _, err := st.LatestPlannedRun(ctx, "Billing", "o/r"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a failed plan left a planned run: %v", err)
	}
}

func TestShowAndApprovePlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, path := openAppStore(t)
	tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "BILL-12"}}}}
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces")}}
	if _, _, err := makePlan(ctx, st, planOpts(t, t.TempDir()), planNames{}, tr, rt, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanShow, Project: "Billing", GitHubRepo: "o/r", Store: path}, &out); err != nil {
		t.Fatalf("show: %v", err)
	}
	if !strings.Contains(out.String(), "waiting for approval") || !strings.Contains(out.String(), "BILL-12") {
		t.Errorf("show:\n%s", out.String())
	}
	out.Reset()
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanApprove, Project: "Billing", GitHubRepo: "o/r", Store: path, By: "naresh"}, &out); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if !strings.Contains(out.String(), "Approved") {
		t.Errorf("approve said %q", out.String())
	}
	out.Reset()
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanShow, Project: "Billing", GitHubRepo: "o/r", Store: path}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "approved by naresh") {
		t.Errorf("show after approval:\n%s", out.String())
	}
}

// With no --store, afm plan looks in ~/.afm and never creates a store to
// show a plan.
func TestShowPlanDefaultsTheStoreToHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var out bytes.Buffer
	if err := Plan(context.Background(), cli.PlanOptions{Mode: cli.PlanShow, Project: "Billing", GitHubRepo: "o/r"}, &out); err != nil || !strings.Contains(out.String(), "No plan waiting") {
		t.Errorf("Plan show with no store = %v, %q; want no plan", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".afm", "afm.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("showing a plan made a store: %v", err)
	}
}

// Making a plan stops at the first thing it cannot open, before any
// architect turn.
func TestMakePlanRefusesWhatItCannotOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := pack.Pack{Tracker: pack.Tracker{Kind: pack.KindCommand, Program: "/bin/true", Team: "J"}}
	ok := planOpts(t, t.TempDir())
	ok.TimeCap, ok.UsageMax = time.Minute, 0.8
	noCap := ok
	noCap.TimeCap = 0
	noRepo := ok
	noRepo.GitHubRepo = ""
	ok.Store = filepath.Join(file, "afm.db") // its directory is a file
	for _, tc := range []struct {
		name string
		p    pack.Pack
		o    cli.PlanOptions
		want string
	}{
		{"no Linear key", linearPack(), ok, "LINEAR_API_KEY"},
		{"no GitHub repository", pack.Default(), noRepo, "names no repository"},
		{"no time cap", cmd, noCap, "time cap"},
		{"store under a file", cmd, ok, "create store directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := planWith(ctx, tc.o, tc.p, noEnv, nil, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("planWith = %v, want an error naming %q", err, tc.want)
			}
		})
	}
}

func TestShowPlanWithNoPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	missing := filepath.Join(t.TempDir(), "afm.db")
	var out bytes.Buffer
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanShow, Project: "Billing", GitHubRepo: "o/r", Store: missing}, &out); err != nil || !strings.Contains(out.String(), "No plan waiting") {
		t.Errorf("no store: %v, %q", err, out.String())
	}
	st, path := openAppStore(t)
	savedPlan(t, st, false) // a plan for Billing is no plan for Other
	out.Reset()
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanShow, Project: "Other", GitHubRepo: "o/r", Store: path}, &out); err != nil || !strings.Contains(out.String(), "No plan waiting to build for Other") {
		t.Errorf("no plan for the project: %v, %q", err, out.String())
	}
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanApprove, Project: "Other", GitHubRepo: "o/r", Store: path}, &out); err == nil || !strings.Contains(err.Error(), "Other") {
		t.Errorf("approving with no plan: err = %v, want a refusal naming the project", err)
	}
}

func TestApproveRefusesAStartedRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, path := openAppStore(t)
	r, _ := st.CreateRun(ctx, store.Run{Epic: "E", State: "running", Repo: "o/r"})
	if err := st.SavePlan(ctx, r.ID, "{}"); err != nil {
		t.Fatal(err)
	}
	err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanApprove, Project: "E", GitHubRepo: "o/r", Store: path, By: "n"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no plan waiting") {
		t.Errorf("err = %v, want a refusal: a started run's plan is not approved again", err)
	}
	if sp, _ := st.GetPlan(ctx, r.ID); sp.Approved() {
		t.Error("the started run's plan was approved")
	}
}

// Once afm run starts a plan, --show still prints it, saying it is building.
func TestShowPrintsThePlanARunIsBuilding(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, path := openAppStore(t)
	r := savedPlan(t, st, true)
	if err := st.SetRunState(ctx, r.ID, store.RunRunning); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanShow, Project: "Billing", GitHubRepo: "o/r", Store: path}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), fmt.Sprintf("Plan for run %d (Billing): approved by naresh", r.ID)) || !strings.Contains(out.String(), ", building") {
		t.Errorf("show of a running plan:\n%s", out.String())
	}
	// Approving still refuses: the running plan is not approved again.
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanApprove, Project: "Billing", GitHubRepo: "o/r", Store: path, By: "n"}, &out); err == nil {
		t.Error("approve of a running plan = nil error, want a refusal")
	}
	if err := st.SetRunState(ctx, r.ID, "finished"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanShow, Project: "Billing", GitHubRepo: "o/r", Store: path}, &out); err != nil || !strings.Contains(out.String(), "No plan") {
		t.Errorf("show after the run finished: %v, %q", err, out.String())
	}
}

func TestShowIsScopedToTheRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, path := openAppStore(t)
	savedPlan(t, st, false) // Billing in o/r
	var out bytes.Buffer
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanShow, Project: "Billing", GitHubRepo: "o/other", Store: path}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No plan waiting to build for Billing in o/other") {
		t.Errorf("show in another repo:\n%s", out.String())
	}
}

// With plans for two projects, the older one is shown and approved as well
// as the newer, and afm run for each finds its own plan.
func TestShowAndApproveActOnTheNamedProject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, path := openAppStore(t)
	runs := map[string]store.Run{}
	for _, project := range []string{"Billing", "Search"} {
		r, _ := st.CreateRun(ctx, store.Run{Epic: project, State: store.RunPlanned, Repo: "o/r"})
		if err := st.SavePlan(ctx, r.ID, `{"order": ["`+project+`-1"]}`); err != nil {
			t.Fatal(err)
		}
		runs[project] = r
	}
	for _, project := range []string{"Billing", "Search"} {
		showAndApprove(t, path, project, runs[project].ID)
		if sp, _ := st.GetPlan(ctx, runs[project].ID); !sp.Approved() {
			t.Errorf("plan of %s is not approved", project)
		}
	}
	for _, project := range []string{"Billing", "Search"} {
		o := cli.RunOptions{Project: project, Team: "T", GitHubRepo: "o/r"}
		r, p, err := approvedRun(ctx, st, o, "n", mustNotPlan(t))
		if err != nil || r.ID != runs[project].ID || p.Rank(project+"-1") != 0 {
			t.Errorf("afm run %s: run %+v, %v; want run %d", project, r, err, runs[project].ID)
		}
	}
}

// showAndApprove shows the project's plan, checks it is run id's, and
// approves it.
func showAndApprove(t *testing.T, path, project string, id int64) {
	t.Helper()
	ctx := context.Background()
	var out bytes.Buffer
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanShow, Project: project, GitHubRepo: "o/r", Store: path}, &out); err != nil {
		t.Fatalf("show %s: %v", project, err)
	}
	if !strings.Contains(out.String(), fmt.Sprintf("run %d (%s)", id, project)) {
		t.Errorf("show %s:\n%s", project, out.String())
	}
	if !strings.Contains(out.String(), `afm plan --approve --project "`+project+`" --github-repo o/r`) {
		t.Errorf("show %s does not say how to approve this plan:\n%s", project, out.String())
	}
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanApprove, Project: project, GitHubRepo: "o/r", Store: path, By: "naresh"}, &out); err != nil {
		t.Fatalf("approve %s: %v", project, err)
	}
}

func TestRunNeedsAnApprovedPlan(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := func(k string) string { return map[string]string{"LINEAR_API_KEY": "lin_key", "USER": "n"}[k] }
	o := cli.RunOptions{Project: "P", Team: "T", GitHubRepo: "o/r", Builders: 1, Version: "v0.1.0", Repo: t.TempDir()}
	err := run(context.Background(), o, env, home)
	if err == nil || !strings.Contains(err.Error(), "no plan to build") {
		t.Fatalf("err = %v, want a refusal with no plan", err)
	}
	st, err := store.Open(context.Background(), filepath.Join(home, ".afm", "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if _, err := st.LatestRun(context.Background()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a run was recorded without a plan: %v", err)
	}
}

var billingRun = cli.RunOptions{Project: "Billing", Team: "BILL", GitHubRepo: "o/r"}

func autoRun() cli.RunOptions {
	o := billingRun
	o.AutoApprovePlan = true
	return o
}

// savedPlan stores a planned Billing run with a plan, approved or not.
func savedPlan(t *testing.T, st *store.Store, approve bool) store.Run {
	t.Helper()
	ctx := context.Background()
	r, _ := st.CreateRun(ctx, store.Run{Epic: "Billing", State: store.RunPlanned, Repo: "o/r"})
	if err := st.SavePlan(ctx, r.ID, `{"order": ["BILL-12"]}`); err != nil {
		t.Fatal(err)
	}
	if !approve {
		return r
	}
	if err := st.ApprovePlan(ctx, r.ID, "naresh"); err != nil {
		t.Fatal(err)
	}
	return r
}

func mustNotPlan(t *testing.T) func(context.Context) (store.Run, error) {
	return func(context.Context) (store.Run, error) {
		t.Error("planned without --auto-approve-plan")
		return store.Run{}, errors.New("must not plan")
	}
}

func TestApprovedRunWithNoPlan(t *testing.T) {
	t.Parallel()
	st, _ := openAppStore(t)
	_, _, err := approvedRun(context.Background(), st, billingRun, "n", mustNotPlan(t))
	if err == nil || !strings.Contains(err.Error(), "afm plan --project") {
		t.Errorf("err = %v, want it to say how to plan", err)
	}
}

func TestApprovedRunWaitingForApproval(t *testing.T) {
	t.Parallel()
	st, _ := openAppStore(t)
	savedPlan(t, st, false)
	_, _, err := approvedRun(context.Background(), st, billingRun, "n", mustNotPlan(t))
	if err == nil || !strings.Contains(err.Error(), "afm plan --approve") {
		t.Errorf("err = %v, want it to say how to approve", err)
	}
}

func TestApprovedRunStartsTheApprovedPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	want := savedPlan(t, st, true)
	r, p, err := approvedRun(ctx, st, billingRun, "n", mustNotPlan(t))
	if err != nil || r.ID != want.ID || p.Rank("BILL-12") != 0 {
		t.Fatalf("run %+v, plan %+v, %v", r, p, err)
	}
	if got, _ := st.GetRun(ctx, r.ID); got.State != "running" {
		t.Errorf("run state = %q, want running", got.State)
	}
}

func TestAutoApprovePlanApprovesAWaitingPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	want := savedPlan(t, st, false)
	r, _, err := approvedRun(ctx, st, autoRun(), "n", mustNotPlan(t))
	if err != nil || r.ID != want.ID {
		t.Fatalf("run %+v, %v", r, err)
	}
	if sp, _ := st.GetPlan(ctx, r.ID); !sp.Approved() || !strings.Contains(sp.ApprovedBy, "auto-approve-plan") {
		t.Errorf("plan = %+v, want approved by --auto-approve-plan", sp)
	}
}

// supersededPlan stores a waiting Billing plan, then a later one a person
// rejected, which stops its run: the older plan is superseded, though it is
// still the newest planned run.
func supersededPlan(t *testing.T, st *store.Store) store.Run {
	t.Helper()
	ctx := context.Background()
	old := savedPlan(t, st, false)
	later := savedPlan(t, st, false)
	if err := st.SetRunState(ctx, later.ID, store.RunStopped); err != nil {
		t.Fatal(err)
	}
	return old
}

// The UI shows a superseded plan as never to be built, so afm plan
// --approve refuses it too.
func TestApproveRefusesASupersededPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, path := openAppStore(t)
	old := supersededPlan(t, st)
	err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanApprove, Project: "Billing", GitHubRepo: "o/r", Store: path, By: "n"}, &bytes.Buffer{})
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "superseded") {
		t.Errorf("err = %v, want a refusal saying it is superseded", err)
	}
	if sp, _ := st.GetPlan(ctx, old.ID); sp.Approved() {
		t.Error("the superseded plan was approved")
	}
}

// afm run refuses a superseded plan; with --auto-approve-plan it plans
// again rather than approving it.
func TestApprovedRunRefusesASupersededPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	old := supersededPlan(t, st)
	_, _, err := approvedRun(ctx, st, billingRun, "n", mustNotPlan(t))
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "superseded") {
		t.Errorf("err = %v, want a refusal saying it is superseded", err)
	}
	called := false
	mk := func(context.Context) (store.Run, error) {
		called = true
		r, _ := st.CreateRun(ctx, store.Run{Epic: "Billing", State: store.RunPlanned, Repo: "o/r"})
		return r, st.SavePlan(ctx, r.ID, `{}`)
	}
	r, _, err := approvedRun(ctx, st, autoRun(), "n", mk)
	if err != nil || !called || r.ID == old.ID {
		t.Errorf("auto-approve: run %d, planned %v, %v; want a new plan built", r.ID, called, err)
	}
	if sp, _ := st.GetPlan(ctx, old.ID); sp.Approved() {
		t.Error("the superseded plan was approved")
	}
}

func TestAutoApprovePlanPlansWhenThereIsNone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	called := false
	mk := func(context.Context) (store.Run, error) {
		called = true
		r, _ := st.CreateRun(ctx, store.Run{Epic: "Billing", State: store.RunPlanned, Repo: "o/r"})
		return r, st.SavePlan(ctx, r.ID, `{}`)
	}
	if _, _, err := approvedRun(ctx, st, autoRun(), "n", mk); err != nil || !called {
		t.Errorf("called %v, err %v", called, err)
	}
}

// A run builds with the builder patterns its plan was approved with, and no
// others: a run asking for different ones is refused, naming both.
func TestApprovedRunNeedsThePlansBuilderPatterns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	r, _ := st.CreateRun(ctx, store.Run{Epic: "Billing", State: store.RunPlanned, Repo: "o/r", BuilderAllow: "Bash(npm *)"})
	if err := st.SavePlan(ctx, r.ID, `{"order": ["BILL-12"]}`); err != nil {
		t.Fatal(err)
	}
	if err := st.ApprovePlan(ctx, r.ID, "naresh"); err != nil {
		t.Fatal(err)
	}
	for _, allow := range [][]string{nil, {"Bash(npm *)", "Bash(npx *)"}} {
		o := billingRun
		o.BuilderAllow = allow
		_, _, err := approvedRun(ctx, st, o, "n", mustNotPlan(t))
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "Bash(npm *)") {
			t.Errorf("run with %q: %v, want it refused naming the plan's patterns", allow, err)
		}
	}
	o := billingRun
	o.BuilderAllow = []string{"Bash(npm *)"}
	if got, _, err := approvedRun(ctx, st, o, "n", mustNotPlan(t)); err != nil || got.ID != r.ID {
		t.Errorf("run with the plan's patterns: %+v, %v", got, err)
	}
}

// GET /runs/{id} shows the run's builder patterns.
func TestRunShowsItsBuilderPatterns(t *testing.T) {
	t.Parallel()
	got := toRun(store.Run{ID: 3, BuilderAllow: "Bash(npm *)\nBash(npx *)"})
	if !slices.Equal(got.BuilderAllow, []string{"Bash(npm *)", "Bash(npx *)"}) {
		t.Errorf("run's patterns = %q", got.BuilderAllow)
	}
	if got := toRun(store.Run{ID: 3}); got.BuilderAllow != nil {
		t.Errorf("run with no patterns shows %q", got.BuilderAllow)
	}
}

// A run started with a risky builder pattern says so, once per risky
// pattern, and says nothing of the safe ones.
func TestRunStartSaysWhichBuilderPatternsAreRisky(t *testing.T) {
	t.Parallel()
	var logged bytes.Buffer
	warnRiskyBuilderPatterns(slog.New(slog.NewTextHandler(&logged, nil)), []string{"Bash(npm ci)", "Bash(sh *)", "Bash(curl *)"})
	out := logged.String()
	for _, p := range []string{"Bash(sh *)", "Bash(curl *)"} {
		if !strings.Contains(out, `pattern="`+p+`"`) {
			t.Errorf("start message lacks %s:\n%s", p, out)
		}
	}
	if !strings.Contains(out, "approved with the plan and repeated on afm run") || !strings.Contains(out, "any command through sh") {
		t.Errorf("start message does not say why or that it was repeated:\n%s", out)
	}
	if strings.Contains(out, "npm ci") || strings.Count(out, "\n") != 2 {
		t.Errorf("start message = %q, want one line per risky pattern", out)
	}
	logged.Reset()
	warnRiskyBuilderPatterns(slog.New(slog.NewTextHandler(&logged, nil)), []string{"Bash(npm ci)"})
	if logged.Len() != 0 {
		t.Errorf("a run with only safe patterns says %q", logged.String())
	}
}

// GET /runs/{id} and the plan page say why each risky builder pattern is
// risky, and leave the safe ones out.
func TestRunMarksItsRiskyBuilderPatterns(t *testing.T) {
	t.Parallel()
	got := toRun(store.Run{ID: 3, BuilderAllow: "Bash(npm ci)\nBash(npx *)"})
	if len(got.BuilderRisks) != 1 || !strings.Contains(got.BuilderRisks["Bash(npx *)"], "fetch a package") {
		t.Errorf("run's risks = %q, want only Bash(npx *) marked", got.BuilderRisks)
	}
	if got := toRun(store.Run{ID: 3, BuilderAllow: "Bash(npm ci)"}); got.BuilderRisks != nil {
		t.Errorf("run with only safe patterns marks %q", got.BuilderRisks)
	}
}

// GET /runs/{id} shows the plan usage limits the run started with.
func TestRunShowsItsUsageLimits(t *testing.T) {
	t.Parallel()
	got := toRun(store.Run{ID: 3, UsageMax: 0.8, WeeklyCap: 0.95})
	if got.UsageMax != 0.8 || got.WeeklyCap != 0.95 {
		t.Errorf("run's limits = %v, %v", got.UsageMax, got.WeeklyCap)
	}
}

// A run with no added patterns gives its builder exactly today's tools; one
// with some adds them and keeps the disallowed list. QA and the reviewer get
// none of them.
func TestBuilderArgsTakeOnlyTheRunsPatterns(t *testing.T) {
	t.Parallel()
	want := "--permission-mode acceptEdits --allowedTools mcp__afm,Bash(go *),Bash(gofmt *),Bash(make *),Bash(git add *)," +
		"Bash(git commit *),Bash(git status *),Bash(git diff *),Bash(git log *),Bash(git show *) " +
		"--disallowedTools Bash(git push *),Bash(git rebase *),Bash(git reset *)"
	if got := strings.Join(builderArgs(nil, nil, nil), " "); got != want {
		t.Errorf("default builder args =\n%s\nwant\n%s", got, want)
	}
	got := strings.Join(builderArgs([]string{"Bash(npm *)"}, nil, nil), " ")
	if !strings.Contains(got, "Bash(git show *),Bash(npm *) --disallowedTools Bash(git push *)") {
		t.Errorf("builder args with a pattern = %s", got)
	}
	for _, a := range [][]string{reviewerArgs("", nil, false), qaArgs([]string{"make test"}, "", false)} {
		if strings.Contains(strings.Join(a, " "), "npm") {
			t.Errorf("args %q take the builder's patterns", a)
		}
	}
}
