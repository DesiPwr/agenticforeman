package app

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// historyLister is a fakeLister whose tickets also have a history.
type historyLister struct {
	fakeLister
	history map[string][]tracker.Activity
	err     error
}

func (h *historyLister) History(_ context.Context, key string) ([]tracker.Activity, error) {
	return h.history[key], h.err
}

func moved(status string) tracker.Activity { return tracker.Activity{Moved: status} }

func said(author, body string) tracker.Activity {
	return tracker.Activity{Comment: tracker.Comment{Author: author, Body: body}}
}

// qaFailedByHand is XY-4133's history: built and merged outside this afm,
// failed by QA with a verdict comment, then moved back to the ready status
// by hand.
var qaFailedByHand = []tracker.Activity{
	moved("Todo"), said("Dev", "Starting on it."), moved("In Progress"), moved("Done"),
	said("Tess", "FND-XY-4133-001: AC-08 failed, the export drops the last row."), moved("QA Failed"),
	said("Op", "Please fix AC-08."), moved("Todo"),
}

func planQA(t *testing.T, history []tracker.Activity) (*store.Store, store.Run) {
	t.Helper()
	ctx := context.Background()
	st, _ := openAppStore(t)
	tr := &historyLister{
		fakeLister: fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "T-1", Project: "Billing"}}}},
		history:    map[string][]tracker.Activity{"T-1": history},
	}
	o := planOpts(t, t.TempDir())
	o.Tickets, o.QAFailedState, o.DoneState = []string{"T-1"}, "QA Failed", "Done"
	r, _, err := makePlan(ctx, st, o, planNames{}, tr, &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces")}}, io.Discard)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	return st, r
}

// A QA Failed ticket moved to the ready status by hand and planned with
// --ticket is a QA rework: its run takes the comments since its merge as
// the tester's, as afm's own QA pickup gives them.
func TestPlanningAQAFailedTicketMovedByHandFilesItsRework(t *testing.T) {
	t.Parallel()
	st, r := planQA(t, qaFailedByHand)
	rs, err := st.ListResumes(context.Background(), "T-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 {
		t.Fatalf("resumes = %+v, want one QA rework", rs)
	}
	got := rs[0]
	if got.RunID != r.ID || got.Round != 1 || got.TakenBy != 0 || got.PR != 0 || got.By != "Tess, Op" {
		t.Errorf("rework = %+v, want round 1 on run %d, untaken, by Tess, Op", got, r.ID)
	}
	for _, want := range []string{"Tess: FND-XY-4133-001: AC-08 failed", "Op: Please fix AC-08."} {
		if !strings.Contains(got.Note, want) {
			t.Errorf("note lacks %q:\n%s", want, got.Note)
		}
	}
	if strings.Contains(got.Note, "Starting on it") {
		t.Errorf("note has a comment from before the merge:\n%s", got.Note)
	}
	if !strings.Contains(got.Reason, "QA Failed") {
		t.Errorf("reason = %q, want it to name QA Failed", got.Reason)
	}
	// The planned run's build takes it, as it takes afm's own bounces.
	if taken, err := st.TakeResume(context.Background(), r.ID, "T-1"); err != nil || taken.ID != got.ID {
		t.Errorf("run %d takes %+v, %v; want the rework", r.ID, taken, err)
	}
}

// The server plans with the pack's QA failed and done statuses.
func TestWithPlanStatesNamesThePacksQAFailedAndDoneStatuses(t *testing.T) {
	t.Parallel()
	p := pack.Pack{Dir: t.TempDir(), Statuses: pack.Statuses{Ready: "To Do", Building: "Doing", Done: "Closed", QAFailed: "QA Failed"}}
	o := withPlanStates(cli.PlanOptions{}, p)
	if o.QAFailedState != "QA Failed" || o.DoneState != "Closed" {
		t.Errorf("QA failed %q, done %q; want the pack's QA Failed and Closed", o.QAFailedState, o.DoneState)
	}
	if o = withPlanStates(cli.PlanOptions{}, pack.Pack{}); o.QAFailedState != "" {
		t.Errorf("with no pack, QA failed = %q, want none", o.QAFailedState)
	}
}

// A history the tracker cannot read plans the ticket as before.
func TestPlanningWithAnUnreadableHistoryFilesNoRework(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, err := range map[string]error{"unsupported": tracker.ErrUnsupported, "failing": errors.New("jira is down")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st, _ := openAppStore(t)
			tr := &historyLister{fakeLister: fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "T-1", Project: "Billing"}}}}, err: err}
			p := plan.Plan{Tickets: []plan.Entry{{Ticket: plan.Ticket{Key: "T-1"}}}}
			if err := planQAReworks(ctx, st, store.Run{ID: 1}, p, tr, "QA Failed", "Done"); err != nil {
				t.Fatalf("planQAReworks: %v", err)
			}
			if rs, _ := st.ListResumes(ctx, "T-1"); len(rs) != 0 {
				t.Errorf("resumes = %+v, want none", rs)
			}
		})
	}
}

// A planned ticket with no QA Failed move since its last merge is briefed
// as today: nothing is filed for it.
func TestPlanningATicketNotFailedByQAFilesNoRework(t *testing.T) {
	t.Parallel()
	for name, h := range map[string][]tracker.Activity{
		"never failed":       {moved("Todo"), said("Dev", "hi"), moved("Done"), moved("Todo")},
		"merged again since": {moved("Done"), said("Tess", "AC-1 failed"), moved("QA Failed"), moved("Todo"), moved("Done"), moved("Todo")},
		"no history":         nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st, _ := planQA(t, h)
			rs, err := st.ListResumes(context.Background(), "T-1")
			if err != nil {
				t.Fatal(err)
			}
			if len(rs) != 0 {
				t.Errorf("resumes = %+v, want none", rs)
			}
		})
	}
}

// afm's own QA pickup already filed the rework: planning files no second
// one.
func TestPlanningAQAFailedTicketAfmAlreadyBouncedFilesNoSecond(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	done, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "t", State: store.RunFinished, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RequestResume(ctx, store.Resume{RunID: done.ID, TicketKey: "T-1", By: "Tess", Note: "x", Round: 1, PR: 5}); err != nil {
		t.Fatal(err)
	}
	if err := fileQARework(ctx, st, store.Run{ID: done.ID + 1}, "T-1", qaFailedByHand, "QA Failed", "Done"); err != nil {
		t.Fatal(err)
	}
	rs, err := st.ListResumes(ctx, "T-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 {
		t.Errorf("resumes = %+v, want only afm's own", rs)
	}
}

func TestQAReworkReadsTheHistory(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		h    []tracker.Activity
		ok   bool
		want []string
	}{
		{"failed after a move to done", qaFailedByHand, true, []string{"FND-XY-4133-001: AC-08 failed, the export drops the last row.", "Please fix AC-08."}},
		{"afm's merged comment is a merge", []tracker.Activity{said("", "old"), said("afm", mergedPrefix+"#4"), said("Tess", "bad"), moved("qa failed")}, true, []string{"bad"}},
		{"no merge seen takes every comment", []tracker.Activity{said("Tess", "bad"), moved("QA Failed")}, true, []string{"bad"}},
		{"done after the failure", []tracker.Activity{moved("QA Failed"), moved("Done")}, false, nil},
		{"never failed", []tracker.Activity{moved("Done")}, false, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := qaRework(tc.h, "QA Failed", "Done")
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("comments = %+v, want %q", got, tc.want)
			}
			for i, w := range tc.want {
				if got[i].Body != w {
					t.Errorf("comment %d = %q, want %q", i, got[i].Body, w)
				}
			}
		})
	}
}
