package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const dev50Criteria = "## Acceptance criteria\n- totals show in cents"

// rerunFixture is a server where DEV-50 was held in an earlier run of
// Next, then held again in run ended, whose plan of it a person approved
// with run options. The tracker still has the criteria planned.
type rerunFixture struct {
	*startFixture
	t       *testing.T
	q       *fakeQueue
	tickets map[string]tracker.Ticket
	opts    api.RunOptions
	earlier store.Run
	ended   store.Run
}

func newRerunFixture(t *testing.T) *rerunFixture {
	t.Helper()
	ctx := context.Background()
	f := &rerunFixture{startFixture: newStartFixture(t), q: &fakeQueue{}, opts: planRunOptions(t),
		tickets: map[string]tracker.Ticket{"DEV-50": {Key: "DEV-50", Description: dev50Criteria}}}
	f.b.cfg.Queue = func() (ticketQueue, error) { return f.q, nil }
	f.b.cfg.Tracker = func() (ticketGetter, error) { return fakeTracker{tickets: f.tickets}, nil }
	f.earlier = plannedRun(t, f.st, "Next", plan.Ticket{Key: "DEV-50"})
	holdIn(t, f.st, f.earlier, "an earlier hold")
	f.ended = plannedWith(t, f.st, f.opts, false)
	entry := plan.Ticket{Key: "DEV-50", Repo: "o/r", Consumes: []string{"api"}, Criteria: plan.CriteriaSum(dev50Criteria)}
	if err := f.st.SavePlan(ctx, f.ended.ID, mustJSON(t, plan.Derive([]plan.Surface{{Name: "api", Paths: []string{"api/**"}}}, []plan.Ticket{entry}, nil))); err != nil {
		t.Fatal(err)
	}
	if err := f.st.ApprovePlan(ctx, f.ended.ID, "bob"); err != nil {
		t.Fatal(err)
	}
	holdIn(t, f.st, f.ended, "the check command was wrong")
	return f
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// holdIn records DEV-50 held for a person in r, and r ended.
func holdIn(t *testing.T, st *store.Store, r store.Run, reason string) {
	t.Helper()
	ctx := context.Background()
	if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-50", State: scheduler.StateHeld, Branch: "afm/dev-50"}); err != nil {
		t.Fatal(err)
	}
	body := mustJSON(t, map[string]string{"reason": reason, "decision": reason})
	if _, err := st.AppendEvent(ctx, store.Event{RunID: r.ID, Kind: scheduler.EventStallHeld, Subject: "DEV-50", Body: body}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRunState(ctx, r.ID, store.RunFinished); err != nil {
		t.Fatal(err)
	}
}

// Resuming a held ticket whose run ended starts one run of it on the same
// plan, with no new approval, and its earlier held entries leave the
// inbox, marked superseded on their timelines.
func TestResumingAHeldTicketOfAnEndedRunRerunsItsApprovedPlan(t *testing.T) {
	t.Parallel()
	f := newRerunFixture(t)
	ctx := context.Background()
	if err := f.st.MarkTicketRetried(ctx, f.ended.ID, "DEV-50"); err != nil {
		t.Fatal(err)
	}
	res, err := f.b.Resume(ctx, api.Latest, "DEV-50", api.ResumeOptions{By: "ana", Note: "the check is fixed"})
	if err != nil {
		t.Fatal(err)
	}
	// A resume by a person reruns the same plan: its one retry is spent.
	if retried, err := f.st.TicketRetried(ctx, res.Rerun, "DEV-50"); err != nil || !retried {
		t.Errorf("TicketRetried in the rerun = %v, %v; want true: a resume does not give the retry back", retried, err)
	}
	if res.RunID != f.ended.ID || res.Rerun <= f.ended.ID || res.Replan != "" {
		t.Fatalf("Resume = %+v; want run %d resumed into a new run", res, f.ended.ID)
	}
	starts := f.started()
	if len(starts) != 1 {
		t.Fatalf("starts = %+v, want one", starts)
	}
	got := starts[0]
	if !slices.Equal(got.Tickets, []string{"DEV-50"}) || got.Repo != f.opts.Repo || got.Base != "dev" || got.Builders != 3 ||
		!slices.Equal(got.BuilderAllow, f.opts.BuilderAllow) || !slices.Equal(got.Checks, f.opts.Checks) ||
		!reflect.DeepEqual(got.OtherRepos, f.opts.OtherRepos) || got.AutoApprovePlan {
		t.Errorf("rerun started with %+v; want the plan's options for DEV-50 alone", got)
	}
	checkRerunPlan(t, f.st, res.Rerun, f.ended.ID)
	checkHeldGone(t, f)
	if taken, err := f.st.TakeResume(ctx, res.Rerun, "DEV-50"); err != nil || taken.Note != "the check is fixed" {
		t.Errorf("the rerun's resume = %+v, %v; want ana's note", taken, err)
	}
	if len(f.q.moves) != 1 || len(f.q.comments) != 1 || !strings.Contains(f.q.comments[0], "run "+itoa(res.Rerun)) {
		t.Errorf("tracker moves %v, comments %v; want one of each, naming the rerun", f.q.moves, f.q.comments)
	}
}

// checkHeldGone checks no plan waits for approval and neither of DEV-50's
// held entries is left in any inbox, the earlier one marked superseded.
func checkHeldGone(t *testing.T, f *rerunFixture) {
	t.Helper()
	ctx := context.Background()
	items, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind == "plan" || it.Ticket == "DEV-50" {
			t.Errorf("inbox after the rerun has %+v", it)
		}
	}
	for _, r := range []store.Run{f.earlier, f.ended} {
		if items, _ := f.b.Inbox(ctx, api.RunRef(r.ID)); slices.ContainsFunc(items, func(it api.InboxItem) bool { return it.Ticket == "DEV-50" }) {
			t.Errorf("run %d's inbox still has DEV-50: %+v", r.ID, items)
		}
	}
	steps, err := f.b.TicketTimeline(ctx, api.RunRef(f.earlier.ID), "DEV-50")
	if err != nil || !slices.ContainsFunc(steps, func(s api.TimelineStep) bool {
		return s.Title == "Superseded" && strings.Contains(s.Detail, "resumed by ana")
	}) {
		t.Errorf("earlier run's timeline = %+v, %v; want it superseded by ana's resume", steps, err)
	}
}

// checkRerunPlan checks run id's plan is DEV-50 alone, approved for the
// person's resume of run from.
func checkRerunPlan(t *testing.T, st *store.Store, id, from int64) {
	t.Helper()
	saved, err := st.GetPlan(context.Background(), id)
	if err != nil || !saved.Approved() || !strings.Contains(saved.ApprovedBy, "ana") || !strings.Contains(saved.ApprovedBy, itoa(from)) {
		t.Fatalf("rerun plan = %+v, %v; want approved by ana's resume of run %d", saved, err, from)
	}
	p, err := plan.Load(saved.Body)
	if e, ok := p.Ticket("DEV-50"); err != nil || !ok || len(p.Tickets) != 1 || !slices.Equal(e.Consumes, []string{"api"}) || !slices.Equal(p.Picked, []string{"DEV-50"}) {
		t.Errorf("rerun plan = %+v, %v; want DEV-50 alone as approved", p, err)
	}
}

// A resume that asks to re-plan, of a ticket whose criteria changed since
// its plan was approved, or of a run afm kept no options for, starts no
// run: the ticket waits for the next plan, saying why.
func TestAResumeThatCannotRerunWaitsForTheNextPlan(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(f *rerunFixture)
		o     api.ResumeOptions
		why   string
	}{
		{"asked to re-plan", func(*rerunFixture) {}, api.ResumeOptions{Replan: true}, "asked for a new plan"},
		{"criteria changed", func(f *rerunFixture) {
			f.tickets["DEV-50"] = tracker.Ticket{Key: "DEV-50", Description: dev50Criteria + " and euros"}
		}, api.ResumeOptions{}, "criteria changed"},
		{"no run options", func(f *rerunFixture) {
			// A newer run, planned with no run options kept, holds it last.
			r := plannedRun(f.t, f.st, "Next", plan.Ticket{Key: "DEV-50"})
			if err := f.st.ApprovePlan(context.Background(), r.ID, "bob"); err != nil {
				f.t.Fatal(err)
			}
			holdIn(f.t, f.st, r, "held again")
		}, api.ResumeOptions{}, "no run options"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRerunFixture(t)
			f.t = t
			tt.setup(f)
			tt.o.By = "ana"
			res, err := f.b.Resume(context.Background(), api.Latest, "DEV-50", tt.o)
			if err != nil {
				t.Fatal(err)
			}
			if res.Rerun != 0 || !strings.Contains(res.Replan, tt.why) || len(f.started()) != 0 {
				t.Errorf("Resume = %+v with %d starts; want no rerun, saying %q", res, len(f.started()), tt.why)
			}
			if len(f.q.moves) != 1 || f.q.moves[0] != "DEV-50 Todo" {
				t.Errorf("tracker moves = %v, want DEV-50 back in Todo for the next plan", f.q.moves)
			}
		})
	}
}

// A resume may change the rerun's checks and builder patterns; patterns
// other than the plan's are refused, naming the change, until confirmed.
func TestAResumeChangingBuilderPatternsNeedsAConfirmation(t *testing.T) {
	t.Parallel()
	f := newRerunFixture(t)
	ctx := context.Background()
	o := api.ResumeOptions{By: "ana", Checks: []string{"go test ./..."}, BuilderAllow: []string{"Bash(npm *)", "Bash(docker *)"}}
	_, err := f.b.Resume(ctx, api.Latest, "DEV-50", o)
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "Bash(docker *)") || !strings.Contains(err.Error(), "confirm") {
		t.Fatalf("unconfirmed pattern change = %v; want a conflict naming the new pattern", err)
	}
	if len(f.q.moves) != 0 || len(f.started()) != 0 {
		t.Fatalf("an unconfirmed pattern change moved %v and started %d runs", f.q.moves, len(f.started()))
	}
	if tk, _ := f.st.GetTicket(ctx, f.ended.ID, "DEV-50"); tk.State != scheduler.StateHeld {
		t.Errorf("DEV-50 = %s after a refused resume, want still held", tk.State)
	}
	o.ConfirmPatterns = true
	res, err := f.b.Resume(ctx, api.Latest, "DEV-50", o)
	if err != nil || res.Rerun == 0 {
		t.Fatalf("confirmed Resume = %+v, %v; want a rerun", res, err)
	}
	got := f.started()[0]
	if !slices.Equal(got.Checks, o.Checks) || !slices.Equal(got.BuilderAllow, o.BuilderAllow) {
		t.Errorf("rerun started with checks %v and patterns %v; want the resume's", got.Checks, got.BuilderAllow)
	}
	if got.ChecksFilled {
		t.Error("the resume's checks are marked filled; a continue would replace them with the project's or pack's")
	}
	if r, _ := f.st.GetRun(ctx, res.Rerun); r.BuilderAllow != strings.Join(o.BuilderAllow, "\n") {
		t.Errorf("rerun's patterns = %q, want the confirmed ones", r.BuilderAllow)
	}
}
