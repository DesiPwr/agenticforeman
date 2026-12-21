package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// askBackend keeps review's questions in afm (questions = "afm") with a
// tracker that can file them when a person asks.
func askBackend(t *testing.T) (*backend, int64, *questionTracker, []api.PersonDecision) {
	t.Helper()
	tr := &questionTracker{comments: map[string][]tracker.Comment{}}
	b, id := trackerBackend(t, tr)
	b.cfg.Pack.Intake.Questions = ""
	d, err := draftNow(context.Background(), b, id, api.IntakeDraftRequest{Repo: t.TempDir()})
	if err != nil || !d.Waiting || len(d.Decisions) != 2 {
		t.Fatalf("IntakeDraft = %+v, %v", d, err)
	}
	if len(tr.filed) != 0 {
		t.Fatalf("filed %d with questions kept in afm; nothing is filed without a person asking", len(tr.filed))
	}
	return b, id, tr, d.Decisions
}

// Asking files one question ticket and links the decision to it; asking
// again files none and names it; its answer there settles the decision,
// and the other question stays in afm.
func TestAskOneDecisionInTheTracker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b, id, tr, ds := askBackend(t)
	checkCanAsk(t, b, id, true, true)

	got, err := b.AskDecision(ctx, ds[0].ID, api.AskOptions{})
	if err != nil {
		t.Fatalf("AskDecision: %v", err)
	}
	if len(tr.filed) != 1 || got.TrackerKey != "J-1" || got.TrackerURL != "https://jira.example/J-1" || got.CanAsk ||
		!strings.Contains(got.Asked, "J-1") {
		t.Fatalf("asked = %+v after filing %d; want one ticket, linked", got, len(tr.filed))
	}
	q := tr.filed[0]
	if q.Summary != "Q: Are totals net or gross?" || q.Blocks != "DEV-10" || q.Team != "J" || q.Project != "Billing" ||
		!slices.Equal(q.Options, []string{"Net", "Gross"}) || q.Recommended != 1 || !strings.Contains(q.Context, "product") {
		t.Errorf("filed %+v, want the question as the pack's tracker files it", q)
	}
	checkCanAsk(t, b, id, false, true)

	again, err := b.AskDecision(ctx, ds[0].ID, api.AskOptions{})
	if err != nil || len(tr.filed) != 1 || again.TrackerKey != "J-1" || !strings.Contains(again.Asked, "already") {
		t.Fatalf("second ask = %+v, %v after filing %d; want none filed and J-1 named", again, err, len(tr.filed))
	}

	tr.comments["J-1"] = []tracker.Comment{{Author: "Pat", Body: "Answer: 2"}}
	if err := b.readAnswers(ctx); err != nil {
		t.Fatalf("readAnswers: %v", err)
	}
	s, _ := b.IntakeStatus(ctx, id)
	if s.Questions[0].Answer != 2 || s.Questions[0].AnsweredBy != "Pat" || s.Questions[1].State != "open" || s.Questions[1].TrackerKey != "" {
		t.Errorf("questions = %+v, want the first settled from J-1 and the second still in afm", s.Questions)
	}
}

// The reply to asking says who the question is assigned to, or that nobody
// is, so a person knows when nobody was told. One made but not assigned is
// not filed again.
func TestAskSaysWhoTheQuestionIsAssignedTo(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		assignee   string
		unassigned bool
		after      error
		want       string
	}{
		{name: "assigned", assignee: "ann", want: "It is assigned to ann."},
		{name: "no owner found", unassigned: true, want: "It has no assignee"},
		{name: "assigning failed", unassigned: true, after: errors.New("user is suspended"), want: "It has no assignee"},
		{name: "tracker does not say", want: "did not say whether it has an assignee"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			b, _, tr, ds := askBackend(t)
			tr.assignee, tr.unassigned, tr.after = tt.assignee, tt.unassigned, tt.after
			got, err := b.AskDecision(ctx, ds[0].ID, api.AskOptions{})
			if err != nil || got.TrackerKey != "J-1" || !strings.Contains(got.Asked, tt.want) {
				t.Errorf("asked = %q (%s), %v; want J-1 and %q", got.Asked, got.TrackerKey, err, tt.want)
			}
			if _, err := b.AskDecision(ctx, ds[0].ID, api.AskOptions{}); err != nil || len(tr.filed) != 1 {
				t.Errorf("asking again = %v after filing %d, want one ticket", err, len(tr.filed))
			}
		})
	}
}

// A person asking files any decision, whatever its kind: an operator
// decision the run keeps in afm is filed when asked.
func TestAskFilesAnOperatorDecision(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b, _, tr, _ := askBackend(t)
	r, err := b.st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "n", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	d, err := b.st.FilePersonDecision(ctx, store.PersonDecision{RunID: r.ID, Asker: "architect", Kind: store.PersonDecisionOperator,
		Question: "Prune Docker's damaged image store?", Tickets: []string{"DEV-10"}, Options: []string{"Prune it", "Leave it"},
		Recommended: 1, Reason: "builds cannot pull images"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.AskDecision(ctx, d.ID, api.AskOptions{})
	if err != nil {
		t.Fatalf("AskDecision: %v", err)
	}
	if len(tr.filed) != 1 || got.TrackerKey == "" || got.Kind != store.PersonDecisionOperator || tr.filed[0].Summary != "Q: Prune Docker's damaged image store?" {
		t.Fatalf("asked = %+v after filing %+v; want the operator decision filed", got, tr.filed)
	}
	if got.InTrackerBecause != decision.BecauseAsked {
		t.Errorf("in the tracker because %q, want %q", got.InTrackerBecause, decision.BecauseAsked)
	}
}

// A decision whose question is too long for a title is not filed until a
// one-line question is written: asking it without one is refused, and
// asking with one files it under that title, the question in full in the
// description.
func TestAskNeedsAOneLineQuestion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b, _, tr, _ := askBackend(t)
	r, err := b.st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "n", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	long := "XY-4065's criteria want the sixty-minute timer to start when the truck leaves the yard, but the stack's clock " +
		"starts it at dispatch; which start does the timer use?"
	d, err := b.st.FilePersonDecision(ctx, store.PersonDecision{RunID: r.ID, Asker: "architect", Question: long,
		Tickets: []string{"DEV-10"}, Options: []string{"Yard exit", "Dispatch"}, Recommended: 1, Reason: "the criteria say so"})
	if err != nil {
		t.Fatal(err)
	}
	if one, _ := b.Decision(ctx, d.ID); !one.NeedsTitle {
		t.Errorf("decision = %+v, want it to say it needs a one-line question", one)
	}
	if _, err := b.AskDecision(ctx, d.ID, api.AskOptions{}); !errors.Is(err, api.ErrInvalid) || len(tr.filed) != 0 {
		t.Fatalf("asking with no one-line question = %v after filing %d; want it refused, none filed", err, len(tr.filed))
	}
	if _, err := b.AskDecision(ctx, d.ID, api.AskOptions{Title: strings.Repeat("a", 81) + "?"}); !errors.Is(err, api.ErrInvalid) || len(tr.filed) != 0 {
		t.Fatalf("asking with too long a title = %v after filing %d; want it refused, none filed", err, len(tr.filed))
	}
	got, err := b.AskDecision(ctx, d.ID, api.AskOptions{Title: "Does XY-4065's timer start at yard exit or dispatch?"})
	if err != nil || len(tr.filed) != 1 {
		t.Fatalf("AskDecision with a title = %+v, %v after filing %d", got, err, len(tr.filed))
	}
	q := tr.filed[0]
	if q.Summary != "Q: Does XY-4065's timer start at yard exit or dispatch?" || len(q.Summary) > 83 || !strings.Contains(q.Context, long) {
		t.Errorf("filed %+v, want the one-line question as its title and the question in full in its context", q)
	}
	if got.Title != "Does XY-4065's timer start at yard exit or dispatch?" || got.NeedsTitle {
		t.Errorf("asked = %+v, want the title kept", got)
	}
}

// A decision asked in the tracker can still be answered in afm, which
// leaves the ticket alone; one answered cannot be asked.
func TestAskedDecisionAnsweredInAfm(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b, _, tr, ds := askBackend(t)
	if _, err := b.AskDecision(ctx, ds[0].ID, api.AskOptions{}); err != nil {
		t.Fatalf("AskDecision: %v", err)
	}
	if _, err := b.AnswerDecision(ctx, ds[0].ID, api.AnswerOptions{Option: "1", By: "ann"}); err != nil {
		t.Fatalf("AnswerDecision: %v", err)
	}
	if _, err := b.AnswerDecision(ctx, ds[1].ID, api.AnswerOptions{Option: "1", By: "ann"}); err != nil {
		t.Fatalf("AnswerDecision: %v", err)
	}
	if len(tr.filed) != 1 {
		t.Errorf("filed %d; answering in afm must file nothing", len(tr.filed))
	}
	if _, err := b.AskDecision(ctx, ds[1].ID, api.AskOptions{}); !errors.Is(err, api.ErrConflict) || len(tr.filed) != 1 {
		t.Errorf("asking an answered decision = %v after filing %d; want a conflict and none filed", err, len(tr.filed))
	}
	if _, err := b.AskDecision(ctx, 999, api.AskOptions{}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("asking an unknown decision = %v, want ErrNotFound", err)
	}
}

// A tracker that cannot file questions offers no asking, and refuses one.
func TestAskWithATrackerThatCannotFile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b, id, tr, ds := askBackend(t)
	b.cfg.Questions = func(pack.Pack) (decision.Filer, error) { return nil, errors.New("no LINEAR_API_KEY") }
	checkCanAsk(t, b, id, false, false)
	if _, err := b.AskDecision(ctx, ds[0].ID, api.AskOptions{}); !errors.Is(err, api.ErrInvalid) || len(tr.filed) != 0 {
		t.Errorf("AskDecision = %v after filing %d; want it refused, none filed", err, len(tr.filed))
	}
}

// checkCanAsk checks whether the first and second questions offer asking
// in the tracker, in the open decisions, one decision, the intake page and
// the inbox.
func checkCanAsk(t *testing.T, b *backend, id int64, first, second bool) {
	t.Helper()
	ctx := context.Background()
	open, err := b.OpenDecisions(ctx)
	if err != nil || len(open) != 2 || open[0].CanAsk != first || open[1].CanAsk != second {
		t.Errorf("OpenDecisions = %+v, %v; want can ask %v, %v", open, err, first, second)
	}
	one, err := b.Decision(ctx, open[0].ID)
	if err != nil || one.CanAsk != first {
		t.Errorf("Decision = %+v, %v; want can ask %v", one, err, first)
	}
	s, err := b.IntakeStatus(ctx, id)
	if err != nil || s.Questions[0].CanAsk != first || s.Questions[1].CanAsk != second {
		t.Errorf("IntakeStatus = %+v, %v; want can ask %v, %v", s.Questions, err, first, second)
	}
	in, err := b.Inbox(ctx, api.Latest)
	if err != nil || len(in) != 2 || in[0].CanAsk != first || in[1].CanAsk != second {
		t.Fatalf("Inbox = %+v, %v; want can ask %v, %v", in, err, first, second)
	}
	if strings.Contains(in[1].Text, "afm decide ask") != second {
		t.Errorf("inbox text says how to ask = %v, want %v:\n%s", !second, second, in[1].Text)
	}
}
