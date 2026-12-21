package app

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// peekPlanRunner answers the architect from replies and, before the turn
// numbered at (from zero), reads the plan page of the run being planned.
type peekPlanRunner struct {
	scriptedRunner
	b    *backend
	at   int
	turn int
	got  api.PlanView
	err  error
}

func (p *peekPlanRunner) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	if p.turn == p.at {
		r, err := p.b.st.LatestPlannedRun(ctx, "Billing", "o/r")
		if err == nil {
			p.got, p.err = p.b.RunPlan(ctx, api.RunRef(r.ID))
		} else {
			p.err = err
		}
	}
	p.turn++
	return p.scriptedRunner.Start(ctx, req)
}

var progressTickets = tracker.ReadySet{Ready: []tracker.Ticket{{Key: "BILL-12", Title: "Invoice API"}, {Key: "BILL-13", Title: "Totals"},
	{Key: "BILL-14", Title: "Email"}}}

// Seen 4 Dec 2026 on ORBIT: the plan page said "not found" while the
// architect planned. Now it shows the plan so far: planning, the tickets
// planned of the total, what the architect asks now and each ticket's
// decision, and since when it plans.
func TestRunPlanShowsPlanningProgressMidPlan(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	rt := &peekPlanRunner{scriptedRunner: scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces"), relReply("consumes"), relReply("consumes")}},
		b: f.b, at: 2}
	r, _, err := makePlan(ctx, f.st, planOpts(t, t.TempDir()), planNames{}, &fakeLister{set: progressTickets}, rt, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if rt.err != nil {
		t.Fatalf("RunPlan mid-plan: %v", rt.err)
	}
	v := rt.got
	if v.State != api.PlanPlanning || v.Run.ID != r.ID || v.Progress == nil || v.CreatedAt.IsZero() {
		t.Fatalf("mid-plan: state %q, run %d, progress %+v, created %v; want planning run %d with progress", v.State, v.Run.ID, v.Progress, v.CreatedAt, r.ID)
	}
	pr := v.Progress
	if pr.Planned != 1 || pr.Total != 3 || !strings.Contains(pr.Question, "BILL-13") || !pr.StartedAt.Equal(v.CreatedAt) {
		t.Errorf("progress = %+v; want 1 of 3, asking about BILL-13, started when the run was", pr)
	}
	if len(pr.Tickets) != 1 || pr.Tickets[0].Key != "BILL-12" || pr.Tickets[0].Size != "M" || len(pr.Tickets[0].Produces) != 1 || pr.Tickets[0].At.IsZero() {
		t.Errorf("planned so far = %+v; want BILL-12, size M, producing api", pr.Tickets)
	}
	if len(v.Decisions) != 2 {
		t.Errorf("decisions so far = %+v; want the surface map's and BILL-12's", v.Decisions)
	}
	done, err := f.b.RunPlan(ctx, api.RunRef(r.ID))
	if err != nil || done.State != api.PlanWaiting || done.Progress != nil {
		t.Errorf("once recorded: state %q, progress %+v, %v; want waiting, no progress", done.State, done.Progress, err)
	}
}

// Each ticket planned so far shows the repo the architect routed it to and
// why, so a UI can show routing while a plan of several repos is made.
func TestPlanningProgressShowsEachTicketsRepoAndWhy(t *testing.T) {
	t.Parallel()
	pr := plan.Progress{Total: 1, Planned: 1, Tickets: []plan.Planned{{Key: "W-1", Repo: "o/web", RepoWhy: "only o/web has pages"}}}
	got := toProgress(pr, store.Run{})
	if len(got.Tickets) != 1 || got.Tickets[0].Repo != "o/web" || got.Tickets[0].RepoWhy != "only o/web has pages" {
		t.Errorf("progress tickets = %+v; want W-1 in o/web with why", got.Tickets)
	}
}

// A plan that fails shows on the plan page with its error and how far it
// got, never as not found.
func TestRunPlanShowsAFailedPlan(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces")}}
	if _, _, err := makePlan(ctx, f.st, planOpts(t, t.TempDir()), planNames{}, &fakeLister{set: progressTickets}, rt, &bytes.Buffer{}); err == nil {
		t.Fatal("makePlan with too few replies = nil error")
	}
	runs, err := f.st.AllRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := runs[0] // newest first
	v, err := f.b.RunPlan(ctx, api.RunRef(r.ID))
	if err != nil {
		t.Fatalf("RunPlan of a failed plan: %v", err)
	}
	if v.State != api.PlanFailed || !strings.Contains(v.Error, "no reply scripted") || v.Progress == nil || v.Progress.Planned != 1 {
		t.Errorf("failed plan: state %q, error %q, progress %+v; want failed, its error, 1 planned", v.State, v.Error, v.Progress)
	}
}
