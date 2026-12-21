package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
)

// The architect's answers for six tickets, each of
// which designs the same new machine record.
var sixAnswers = map[string]string{
	"Which shared surfaces": `{"surfaces": [{"name": "workers.machine", "paths": ["internal/worker/**"], "symbols": ["type Machine"], "design": true}], ` +
		`"reason": "each ticket designs the machine record"}`,
	"How does": `{"choices": {"surface:workers.machine": "produces", "size": "M"}, "files": {"surface:workers.machine": ["internal/worker/machine.go"]}, ` +
		`"builds_on": [], "reason": "it designs the machine record"}`,
	"Which foundation ticket": `{"title": "Worker machines: the machine record and protocol as fixed contracts", ` +
		`"criteria": ["type Machine and its stored record exist, with tests", "the protocol's messages are defined, with round-trip tests"], ` +
		`"builds_on": "Builds on {foundation}, which lands the machine record and protocol, and only adds to them.", ` +
		`"reason": "all six design the same machine record, so they build one at a time"}`,
}

// foundationFixture is a backend over the six tickets in a file tracker,
// and a run whose plan of them the architect made with fake answers.
type foundationFixture struct {
	f    *backendFixture
	ft   *filetracker.Tracker
	run  store.Run
	keys []string
	arch *questionRunner
	repo string
}

func newFoundationFixture(t *testing.T) *foundationFixture {
	t.Helper()
	ctx := context.Background()
	ft, err := filetracker.New(t.TempDir(), filetracker.Config{Prefix: "DEV", Statuses: []string{"Backlog", "Todo", "Done"}, Done: []string{"Done"}})
	if err != nil {
		t.Fatal(err)
	}
	ff := &foundationFixture{f: newBackendFixture(t), ft: ft, arch: &questionRunner{answers: sixAnswers}, repo: t.TempDir()}
	for i := range 6 {
		tk, err := ft.Create(ctx, tracker.NewTicket{Team: "DEV", Project: "AgenticForeman 0.2", Status: "Todo", Parent: "DEV-400",
			Title: "Worker machine piece " + string(rune('A'+i)), Description: "Adds part of the worker machines.\n\n## Acceptance criteria\n\n* It works on a worker\n"})
		if err != nil {
			t.Fatal(err)
		}
		ff.keys = append(ff.keys, tk.Key)
	}
	if out, err := exec.CommandContext(ctx, "git", "init", "-q", ff.repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	ff.f.b.cfg.Tracker = func() (ticketGetter, error) { return ft, nil }
	ff.run = ff.plan(t)
	return ff
}

// plan makes a new run's plan of the six, as afm plan does: with the
// sets the operator declined before.
func (ff *foundationFixture) plan(t *testing.T) store.Run {
	t.Helper()
	ctx := context.Background()
	st := ff.f.st
	r, err := st.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.2", StartedBy: "n", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	var tickets []plan.Ticket
	for _, k := range ff.keys {
		got, err := ff.ft.Get(ctx, k)
		if err != nil {
			t.Fatal(err)
		}
		tickets = append(tickets, plan.Ticket{Key: k, Title: got.Title, Project: got.Project, Description: got.Description})
	}
	declined, err := declinedFoundations(ctx, st, tickets)
	if err != nil {
		t.Fatal(err)
	}
	arch, err := plan.NewArchitect(ff.arch, st, plan.ArchitectConfig{RunID: r.ID, Dir: ff.repo, Owner: "n"})
	if err != nil {
		t.Fatal(err)
	}
	pl, err := plan.NewPlanner(arch, st, plan.PlannerConfig{RunID: r.ID, Repo: ff.repo, Builders: 6, Team: "DEV", ReadyState: "Todo",
		DeclinedFoundations: declined})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pl.Plan(ctx, tickets); err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return r
}

// Approved with the split, the tracker holds the foundation, each other
// ticket's criteria gain the builds-on line, the plan builds the
// foundation first, and every ticket's timeline records the split.
func TestApprovingWithTheSplitFilesTheFoundation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ff := newFoundationFixture(t)
	b, ref := ff.f.b, api.RunRef(ff.run.ID)
	v, err := b.RunPlan(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if v.Foundation == nil || v.Foundation.PlannedText != "6 in a row, 1 builder at a time" || v.Foundation.WithSplitText != "foundation first, then 6 at once" {
		t.Fatalf("foundation = %+v, want both shapes in plain words", v.Foundation)
	}
	if _, err := b.ApprovePlan(ctx, ref, "ann"); !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "--with-split") {
		t.Errorf("approving without saying which: err = %v, want a conflict naming the choice", err)
	}
	v, err = b.ApprovePlanSplit(ctx, ref, "ann", api.SplitWith)
	if err != nil {
		t.Fatalf("approve with the split: %v", err)
	}
	if v.State != api.PlanApproved || v.Foundation.Decision != plan.FoundationAccepted || v.Foundation.Key != "DEV-7" {
		t.Errorf("approved plan = %s, foundation %+v", v.State, v.Foundation)
	}
	ff.checkFiled(t, v)
	if v.Tickets[0].Key != "DEV-7" {
		t.Errorf("build order starts with %s, want the foundation", v.Tickets[0].Key)
	}
	// The run's cap, 4 by default, is all that holds them back now.
	if v.Parallelism == nil || v.Parallelism.Peak <= 1 || v.Parallelism.Peak != v.Parallelism.Builders {
		t.Errorf("parallelism = %+v, want as many at once as the cap allows after the foundation", v.Parallelism)
	}
	ff.checkTimelines(t)
}

// checkFiled checks the tracker holds the foundation, under the tickets'
// parent in the ready status, and each other ticket gained its line.
func (ff *foundationFixture) checkFiled(t *testing.T, v api.PlanView) {
	t.Helper()
	ctx := context.Background()
	found, err := ff.ft.Get(ctx, "DEV-7")
	if err != nil || found.Title != v.Foundation.Title || found.Status != "Todo" || found.Project != "AgenticForeman 0.2" || found.Parent != "DEV-400" ||
		!slices.Contains(tracker.CriteriaItems(found.Description), "type Machine and its stored record exist, with tests") {
		t.Errorf("filed foundation = %+v, %v", found, err)
	}
	line := "Builds on DEV-7, which lands the machine record and protocol, and only adds to them."
	for _, k := range ff.keys {
		got, err := ff.ft.Get(ctx, k)
		if err != nil || !slices.Equal(tracker.CriteriaItems(got.Description), []string{"It works on a worker", line}) {
			t.Errorf("%s criteria = %q, %v", k, tracker.CriteriaItems(got.Description), err)
		}
	}
}

// checkTimelines checks every ticket of the split, the foundation
// included, records it on its timeline.
func (ff *foundationFixture) checkTimelines(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	for _, k := range append(slices.Clone(ff.keys), "DEV-7") {
		evs, err := ff.f.st.ListSubjectEvents(ctx, ff.run.ID, k, plan.EventFoundationSplit)
		if err != nil || len(evs) != 1 {
			t.Fatalf("%s split events = %v, %v", k, evs, err)
		}
		s, ok := describe(evs[0], readBody(evs[0].Body), false)
		if !ok || s.Title != "Foundation split out at approval" || !strings.Contains(s.Detail, "DEV-7") {
			t.Errorf("%s timeline step = %+v", k, s)
		}
	}
}

// Approved without the split, the plan is approved as it was, and the
// next plan of the same tickets is not offered it again.
func TestApprovingWithoutTheSplitIsNotOfferedAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ff := newFoundationFixture(t)
	b, ref := ff.f.b, api.RunRef(ff.run.ID)
	before, err := b.RunPlan(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	v, err := b.ApprovePlanSplit(ctx, ref, "ann", api.SplitWithout)
	if err != nil {
		t.Fatalf("approve without the split: %v", err)
	}
	if v.State != api.PlanApproved || v.Foundation.Decision != plan.FoundationDeclined || len(v.Tickets) != 6 || v.Parallelism.Peak != before.Parallelism.Peak {
		t.Errorf("approved plan = %s, foundation %+v, %d tickets", v.State, v.Foundation, len(v.Tickets))
	}
	if _, err := ff.ft.Get(ctx, "DEV-7"); err == nil {
		t.Error("a foundation was filed although declined")
	}
	again := ff.plan(t)
	w, err := b.RunPlan(ctx, api.RunRef(again.ID))
	if err != nil {
		t.Fatal(err)
	}
	if w.Foundation != nil || !strings.Contains(w.ChainStands, "declined") {
		t.Errorf("the next plan = foundation %+v, chain stands %q; want no proposal, saying it was declined", w.Foundation, w.ChainStands)
	}
}

// afm plan --show prints the proposal with both shapes, and afm plan
// --approve takes --with-split, refusing to approve without a choice.
func TestAfmPlanShowsAndSplitsTheFoundation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ff := newFoundationFixture(t)
	open := func() (foundationTracker, error) { return ff.ft, nil }
	o := cli.PlanOptions{Mode: cli.PlanShow, Store: ff.f.path, Project: "AgenticForeman 0.2", GitHubRepo: "o/r", By: "ann"}
	var out bytes.Buffer
	if err := readPlan(ctx, o, pack.Pack{}, open, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Proposed foundation: Worker machines", "As planned: 6 in a row, 1 builder at a time.",
		"With the foundation: foundation first, then", "afm plan --approve --with-split"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("afm plan --show lacks %q:\n%s", want, out.String())
		}
	}
	o.Mode = cli.PlanApprove
	if err := readPlan(ctx, o, pack.Pack{}, open, &out); !errors.Is(err, ErrRefused) {
		t.Errorf("approve with no choice: err = %v, want refused", err)
	}
	o.Split = api.SplitWith
	out.Reset()
	if err := readPlan(ctx, o, pack.Pack{}, open, &out); err != nil {
		t.Fatalf("approve --with-split: %v", err)
	}
	if !strings.Contains(out.String(), "Split out the foundation DEV-7") || !strings.Contains(out.String(), "Approved the plan") {
		t.Errorf("afm plan --approve --with-split said:\n%s", out.String())
	}
}

// The feed offers a plan proposing a foundation with and without it, and
// approving it with the split from there files the foundation.
func TestTheFeedApprovesWithTheSplit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ff := newFoundationFixture(t)
	it := feedItemOf(t, ff.f.b, fmt.Sprintf("plan:%d", ff.run.ID))
	var ids []string
	for _, o := range it.Options {
		ids = append(ids, o.ID)
	}
	if !slices.Equal(ids, []string{optionApproveSplit, optionApproveAsPlanned, "reject", "dismiss"}) || !it.Options[0].Recommended ||
		!strings.Contains(it.Details, "6 in a row, 1 builder at a time") {
		t.Errorf("feed item options %v, details %q", ids, it.Details)
	}
	said, err := ff.f.b.TakeFeedOption(ctx, it, optionApproveSplit, "", "ann")
	if err != nil || !strings.Contains(said, "approved") {
		t.Fatalf("took the split: %q, %v", said, err)
	}
	if _, err := ff.ft.Get(ctx, "DEV-7"); err != nil {
		t.Errorf("no foundation filed: %v", err)
	}
}

// The pack's [plan] foundation_chain reaches the planner.
func TestThePacksFoundationChainReachesThePlanner(t *testing.T) {
	t.Parallel()
	names := namesFrom(pack.Pack{Plan: pack.Plan{FoundationChain: 5}}, func(string) string { return "" }, "afm.db")
	if names.foundationChain != 5 {
		t.Errorf("foundationChain = %d, want the pack's 5", names.foundationChain)
	}
}

// A plan with no proposal is approved as before, and refuses --with-split.
func TestAPlanWithNoProposalTakesNoSplit(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	r := plannedRun(t, f.st, "Next", plan.Ticket{Key: "DEV-50"})
	if _, err := f.b.ApprovePlanSplit(ctx, api.RunRef(r.ID), "ann", api.SplitWith); !errors.Is(err, api.ErrConflict) {
		t.Errorf("with the split: err = %v, want a conflict", err)
	}
	if v, err := f.b.ApprovePlanSplit(ctx, api.RunRef(r.ID), "ann", api.SplitWithout); err != nil || v.State != api.PlanApproved {
		t.Errorf("without the split: %+v, %v", v.State, err)
	}
}
