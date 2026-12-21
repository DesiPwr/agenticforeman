package app

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
)

// questionRunner answers each architect turn by the question it asks, and
// keeps the prompts.
type questionRunner struct {
	mu      sync.Mutex
	answers map[string]string // by a phrase of the question
	prompts []string
}

func (a *questionRunner) Start(_ context.Context, req runtime.Request) (runtime.Result, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prompts = append(a.prompts, req.Prompt)
	_, q, _ := strings.Cut(req.Prompt, "\n# Question\n")
	q, _, _ = strings.Cut(q, "\n# Reply\n")
	for phrase, reply := range a.answers {
		if strings.Contains(q, phrase) {
			return runtime.Result{Text: reply}, nil
		}
	}
	return runtime.Result{Text: "no reply scripted"}, nil
}

const billingSplit = `{"parts": [
 {"repo": "o/web", "title": "Show the invoice total", "criteria": ["The invoice page shows its total"]},
 {"repo": "o/r", "title": "Serve the invoice total", "criteria": ["GET /invoices/{id} returns its total"]}],
 "contract": {"surface": "invoice-api", "producer": "o/r", "text": "GET /invoices/{id} returns {\"total\": int}", "paths": ["api/invoices/**"]},
 "reason": "the page needs a total the API does not serve"}`

// A ticket needing both repos of a project is split at planning into one
// ticket per repo, filed in the tracker, and the run builds each part in its
// own repo: the web part in the web repo's lane, with that repo's checks.
func TestASplitTicketIsBuiltAcrossTheRunsTwoRepos(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, o, web, ft, p := splitPlan(t)
	set, err := ft.ListReady(ctx, tracker.Query{Team: "BILL", Project: "Billing", State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Ready) != 3 {
		t.Errorf("ready tickets = %+v, want BILL-1 and its two parts", set.Ready)
	}
	repos := ticketRepos(p)
	if repos["BILL-2"] != "o/r" || repos["BILL-3"] != "o/web" || repos["BILL-1"] != "" {
		t.Errorf("ticket repos = %v, want BILL-2 in o/r and BILL-3 in o/web, BILL-1 built in neither", repos)
	}
	ro := cli.RunOptions{GitHubRepo: "o/r", Repo: o.Repo, Worktrees: filepath.Join(t.TempDir(), "wt", "r"), Base: "main", Remote: "origin",
		Checks: []string{"make test"}, OtherRepos: o.OtherRepos}
	lanes, err := laneOptions(ctx, st, ro, pack.Default(), p)
	if err != nil {
		t.Fatalf("laneOptions: %v", err)
	}
	if len(lanes) != 1 || lanes[0].GitHubRepo != "o/web" || lanes[0].Repo != web || strings.Join(lanes[0].Checks, ",") != "npm test" {
		t.Fatalf("lanes = %+v, want one for o/web in its clone with its own checks", lanes)
	}
	checkSplitView(t, planView(p, nil))
}

// A ticket split at planning stays in the tracker's ready status. Planning
// the project again, as after a rejected plan, leaves it out as already
// split, never asking the architect to split it again or filing a second
// set of parts; its parts are planned.
func TestPlanningAgainDoesNotSplitATicketTwice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, o, _, ft, _ := splitPlan(t)
	rt := &questionRunner{answers: map[string]string{
		"Which shared surfaces does this": `{"surfaces": [], "reason": "r"}`,
		"How does":                        `{"choices": {"size": "S"}, "reason": "r"}`,
	}}
	_, p, err := makePlan(ctx, st, o, planNames{}, ft, rt, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("second makePlan: %v", err)
	}
	set, err := ft.ListReady(ctx, tracker.Query{Team: "BILL", Project: "Billing", State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Ready) != 3 {
		t.Errorf("ready tickets = %+v, want BILL-1 and its two parts, nothing filed again", set.Ready)
	}
	if _, err := ft.Get(ctx, "BILL-4"); err == nil {
		t.Error("BILL-4 was filed: the ticket was split twice")
	}
	for _, prompt := range rt.prompts {
		if strings.Contains(prompt, "be split into one ticket per repo") || strings.Contains(prompt, "Which of the run's repos is BILL-1") {
			t.Errorf("the architect was asked about BILL-1 again:\n%s", prompt)
		}
	}
	checkReplanned(t, p)
}

// checkReplanned checks a second plan leaves BILL-1 out as already split
// and plans its parts in their repos.
func checkReplanned(t *testing.T, p plan.Plan) {
	t.Helper()
	if _, ok := p.Ticket("BILL-1"); ok {
		t.Error("BILL-1 is planned again, want it left out as split")
	}
	i := slices.IndexFunc(p.LeftOut, func(h plan.HeldTicket) bool { return h.Key == "BILL-1" })
	if i < 0 || !strings.Contains(p.LeftOut[i].Reason, "already split into BILL-2 in o/r and BILL-3 in o/web") {
		t.Errorf("left out = %+v, want BILL-1 named as already split into BILL-2 and BILL-3", p.LeftOut)
	}
	for key, repo := range map[string]string{"BILL-2": "o/r", "BILL-3": "o/web"} {
		if e, ok := p.Ticket(key); !ok || e.Repo != repo {
			t.Errorf("%s = %+v (planned %v), want it planned in %s", key, e, ok, repo)
		}
	}
	// The recorded split still links its parts by their contract, and is
	// shown with the plan a person approves.
	if e, _ := p.Ticket("BILL-2"); !slices.Equal(e.Produces, []string{"invoice-api"}) {
		t.Errorf("BILL-2 produces %v, want invoice-api", e.Produces)
	}
	if e, _ := p.Ticket("BILL-3"); !slices.Equal(e.Consumes, []string{"o/r:invoice-api"}) || !slices.Contains(e.WaitsForContracts, "o/r:invoice-api") {
		t.Errorf("BILL-3 consumes %v, waits for %v; want it consuming o/r:invoice-api and waiting for it", e.Consumes, e.WaitsForContracts)
	}
	if !slices.ContainsFunc(p.Surfaces, func(s plan.Surface) bool { return s.Repo == "o/r" && s.Name == "invoice-api" }) {
		t.Errorf("surfaces = %+v, want o/r's invoice-api", p.Surfaces)
	}
	if len(p.Splits) != 1 || p.Splits[0].Key != "BILL-1" || p.Splits[0].Contract.Ref() != "o/r:invoice-api" {
		t.Errorf("splits = %+v, want BILL-1's split with its contract", p.Splits)
	}
}

// checkSplitView checks the plan page shows BILL-1's split and each repo
// with its name, description and stack.
func checkSplitView(t *testing.T, v api.PlanView) {
	t.Helper()
	if len(v.Splits) != 1 || v.Splits[0].Ticket != "BILL-1" || len(v.Splits[0].Parts) != 2 || v.Splits[0].Contract.Surface != "o/r:invoice-api" {
		t.Errorf("plan view splits = %+v, want BILL-1's split with its contract", v.Splits)
	}
	if len(v.RepoDetails) != 2 || v.RepoDetails[1].Name != "ui" || v.RepoDetails[1].Description != "The billing pages" || v.RepoDetails[0].Stack != "Go" {
		t.Errorf("plan view repo details = %+v, want both repos with their names, descriptions and stacks", v.RepoDetails)
	}
}

// splitPlan plans BILL-1 in a project of o/r (the billing API) and o/web
// (the billing pages, with its own checks), on a real file tracker, with an
// architect that splits it across both. It returns the store, the plan's
// options, the web clone, the tracker and the plan.
func splitPlan(t *testing.T) (*store.Store, cli.PlanOptions, string, *filetracker.Tracker, plan.Plan) {
	t.Helper()
	ctx := context.Background()
	st, _ := openAppStore(t)
	o := planOptsOn(t, t.TempDir(), "main")
	o.RepoName, o.RepoDescription, o.RepoStack = "backend", "The billing API", "Go"
	web := t.TempDir()
	gitIn(t, web, "init", "-q")
	addOrigin(t, web, "o/web", "main")
	o.OtherRepos = []api.RepoOptions{{GitHubRepo: "o/web", Repo: web, Name: "ui", Description: "The billing pages", Stack: "Next.js",
		Checks: []string{"npm test"}}}
	ft, err := filetracker.New(t.TempDir(), filetracker.Config{Prefix: "BILL", Statuses: []string{"Backlog", "Todo", "Done"}, Done: []string{"Done"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ft.Create(ctx, tracker.NewTicket{Team: "BILL", Project: "Billing", Status: "Todo", Title: "Invoice totals",
		Description: "## Acceptance criteria\n\n* A person sees each invoice's total"}); err != nil {
		t.Fatal(err)
	}
	rt := &questionRunner{answers: map[string]string{
		"Which of the run's repos is":       `{"choices": {"repo": "split", "confidence": "sure"}, "reason": "it needs the API and the page"}`,
		"be split into one ticket per repo": billingSplit,
		"Which shared surfaces does this":   `{"surfaces": [], "reason": "r"}`,
		"How does":                          `{"choices": {"size": "S"}, "reason": "r"}`,
	}}
	var out bytes.Buffer
	_, p, err := makePlan(ctx, st, o, planNames{}, ft, rt, &out)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if !strings.Contains(rt.prompts[0], "The billing pages") || !strings.Contains(rt.prompts[0], "The billing API") {
		t.Errorf("the placing turn does not say what each repo holds:\n%s", rt.prompts[0])
	}
	if len(p.Splits) != 1 || len(p.Splits[0].Parts) != 2 {
		t.Fatalf("splits = %+v, want BILL-1 split in two", p.Splits)
	}
	if !strings.Contains(out.String(), "BILL-1 split into BILL-2 (o/r) and BILL-3 (o/web)") {
		t.Errorf("the plan printed for approval does not show the split:\n%s", out.String())
	}
	if _, ok := p.Ticket("BILL-1"); ok {
		t.Error("BILL-1 is planned, want it held as split")
	}
	return st, o, web, ft, p
}
