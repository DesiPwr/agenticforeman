package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ciFinding is the must-fix the gate raised on a CI-config edit: a CI change the
// ticket's criteria do not name.
var ciFinding = review.Finding{Severity: review.MustFix, File: ".github/workflows/ci.yml", Rule: "tooling/CI config/no-reason",
	Summary: "changes CI config, which the ticket's criteria do not ask for: undo it"}

// recordFindings records a review round's findings on key, as the gate's
// Record does.
func recordFindings(t *testing.T, r *rig, key string, fs ...review.Finding) {
	t.Helper()
	body, err := json.Marshal(review.Recorded{Findings: fs})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: review.EventReviewFindings, Subject: key, Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// judgeWithWaivers raises fs on every review, less what the review's
// waivers cover, as the real gate does.
func judgeWithWaivers(fs ...review.Finding) func(in review.Input, run int) review.Outcome {
	return func(in review.Input, _ int) review.Outcome {
		var ws []review.Waiver
		if in.Waivers != nil {
			ws = in.Waivers(context.Background())
		}
		got := review.Waive(fs, ws)
		open := slices.ContainsFunc(got, func(f review.Finding) bool { return f.Severity == review.MustFix })
		return review.Outcome{Passed: !open, Findings: got}
	}
}

// The gate raised the CI change, and the person answers
// the stall's decision with "accept the edit, waive the finding". The
// waiver is kept against the ticket, the next review is given it and
// passes, and the pull request and the ticket say it was waived.
func TestADecisionAnswerWaivesAReviewFinding(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-138")
	recordFindings(t, r, "DEV-138", ciFinding)
	r.gate.judge = judgeWithWaivers(ciFinding)
	d, err := decision.File(ctx, r.store, store.PersonDecision{
		RunID: r.runID, Asker: "architect", Question: "DEV-138 stalled on a review finding: keep the CI change?",
		Tickets: []string{"DEV-138"}, Hold: []string{"DEV-138"},
		Options: []string{"Keep the CI change", "Undo it"}, Recommended: 2, Reason: "the criteria do not name CI",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "accept the edit, waive the finding", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Reason: "the person keeps the CI change"}})
	s.d.Decisions = r.store
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	ws, err := r.store.ReviewWaivers(ctx, "DEV-138")
	if err != nil || len(ws) != 1 || ws[0].File != ciFinding.File || ws[0].By != "Naresh" || ws[0].Note != "accept the edit, waive the finding" {
		t.Fatalf("waivers = %+v, %v; want the CI finding waived by Naresh with the note", ws, err)
	}
	if tk := r.ticket(t, "DEV-138"); tk.State != StateDone {
		t.Fatalf("DEV-138 = %q, want done: the next review passes with the waiver", tk.State)
	}
	body := r.shipper.work("DEV-138").Summary
	if !strings.Contains(body, "Waived by a person") || !strings.Contains(body, "accept the edit, waive the finding") || !strings.Contains(body, ciFinding.File) {
		t.Errorf("pull request body lacks the waived finding:\n%s", body)
	}
	cs := r.said(t, "DEV-138")
	if !slices.ContainsFunc(cs, func(c string) bool { return strings.Contains(c, "Waived") && strings.Contains(c, ciFinding.File) }) {
		t.Errorf("DEV-138's timeline = %q, want the finding waived", cs)
	}
	wantNoNotes(t, r, "DEV-138")
}

// The same through a resume note: afm resume keeps the waiver the note
// names (WaiveNamed, as internal/app's Resume calls it), and the next
// review is given it and passes, the pull request listing it as waived.
func TestAResumeNoteWaiverLetsTheNextReviewPass(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-138")
	recordFindings(t, r, "DEV-138", ciFinding)
	r.gate.judge = judgeWithWaivers(ciFinding)
	note := "the stub needs it in CI: waive ci.yml"
	w, err := WaiveNamed(ctx, r.store, r.runID, "DEV-138", note, note, "ana", "resume")
	if err != nil || len(w.Findings) != 1 || !strings.Contains(w.Say(), ciFinding.File) {
		t.Fatalf("WaiveNamed = %+v, %v; want the CI finding waived and named", w, err)
	}
	if err := finish(t, runAsync(ctx, r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := r.ticket(t, "DEV-138"); tk.State != StateDone {
		t.Fatalf("DEV-138 = %q, want done: the next review passes with the waiver", tk.State)
	}
	if body := r.shipper.work("DEV-138").Summary; !strings.Contains(body, "Waived by a person (ana, resume)") || !strings.Contains(body, "the stub needs it") {
		t.Errorf("pull request body lacks the waived finding:\n%s", body)
	}
}

func TestWaivedSay(t *testing.T) {
	open := []review.Finding{ciFinding}
	for _, tt := range []struct {
		w    Waived
		want string
	}{
		{Waived{Findings: open, Open: open, Asked: true}, "Waived by a person"},
		{Waived{Asked: true}, "none is open on this ticket, so nothing was waived"},
		{Waived{Asked: true, Open: open}, "names none of the open ones, so nothing was waived"},
		{Waived{Open: open}, "The note waives no review finding. To waive one, say waive and name its file: " + ciFinding.File},
		{Waived{}, ""},
	} {
		got := tt.w.Say()
		if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
			t.Errorf("Say(%+v) = %q, want it to say %q", tt.w, got, tt.want)
		}
	}
}

// An answer that names no open finding waives nothing, and the ticket's
// timeline says so.
func TestADecisionAnswerNamingNoFindingWaivesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-138")
	other := review.Finding{Severity: review.MustFix, File: "api.go", Summary: "500 on an empty list"}
	recordFindings(t, r, "DEV-138", ciFinding, other)
	d, err := decision.File(ctx, r.store, store.PersonDecision{
		RunID: r.runID, Asker: "architect", Question: "Keep the CI change?", Tickets: []string{"DEV-138"}, Hold: []string{"DEV-138"},
		Options: []string{"Keep it", "Undo it"}, Recommended: 2, Reason: "r",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "waive main.go", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Reason: "kept"}})
	s.d.Decisions = r.store
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ws, _ := r.store.ReviewWaivers(ctx, "DEV-138"); len(ws) != 0 {
		t.Errorf("waivers = %+v, want none", ws)
	}
	cs := r.said(t, "DEV-138")
	if !slices.ContainsFunc(cs, func(c string) bool { return strings.Contains(c, "nothing was waived") }) {
		t.Errorf("DEV-138's timeline = %q, want it saying nothing was waived", cs)
	}
	wantNoNotes(t, r, "DEV-138")
}
