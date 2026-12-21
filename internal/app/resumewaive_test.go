package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// recordReview records a review round of DEV-31 that raised fs, as the
// gate's Record does.
func recordReview(t *testing.T, f *backendFixture, fs ...review.Finding) {
	t.Helper()
	body, err := json.Marshal(review.Recorded{Findings: fs})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: review.EventReviewFindings, Subject: "DEV-31", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// A resume note that waives an open finding by its file keeps the waiver
// for every later review, and afm says which finding it waived, in its
// reply, on the ticket and on its timeline.
func TestAResumeNoteWaivesANamedOpenFinding(t *testing.T) {
	t.Parallel()
	f, q := resumeFixture(t)
	stallHeld(t, f)
	ci := review.Finding{Severity: review.MustFix, File: ".github/workflows/ci.yml", Rule: "tooling/CI config/no-reason", Summary: "CI change not asked for"}
	recordReview(t, f, ci, review.Finding{Severity: review.MustFix, File: "api.go", Line: 9, Summary: "500 on an empty list"})
	ctx := context.Background()
	note := "keep the CI change: waive the finding on .github/workflows/ci.yml"
	got, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{Note: note, By: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Waived, "Waived") || !strings.Contains(got.Waived, ci.File) || strings.Contains(got.Waived, "api.go") {
		t.Errorf("Waived = %q, want the CI finding named and api.go not", got.Waived)
	}
	ws, err := f.st.ReviewWaivers(ctx, "DEV-31")
	if err != nil || len(ws) != 1 || ws[0].File != ci.File || ws[0].By != "ana" || ws[0].Via != "resume" || ws[0].Note != note {
		t.Fatalf("waivers = %+v, %v; want ana's waiver of the CI finding", ws, err)
	}
	if len(q.comments) != 1 || !strings.Contains(q.comments[0], "Waived") || !strings.Contains(q.comments[0], ci.File) {
		t.Errorf("tracker comments = %v, want the waiver named", q.comments)
	}
	evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, "DEV-31", EventResumeAsked)
	if err != nil || len(evs) != 1 {
		t.Fatalf("resume events = %v, %v", evs, err)
	}
	var b eventBody
	if err := json.Unmarshal([]byte(evs[0].Body), &b); err != nil || !strings.Contains(resumeAskedDetail(b), ci.File) {
		t.Errorf("timeline detail = %q, want the waiver named", resumeAskedDetail(b))
	}
	// The next review is given it, and the CI finding no longer blocks.
	after := review.Waive([]review.Finding{ci}, scheduler.GateWaivers(ws))
	if after[0].Severity != review.ShouldFix || !review.IsWaived(after[0]) {
		t.Errorf("the next review's finding = %+v, want it waived", after[0])
	}
}

// A note that asks to waive but names no open finding waives nothing, and
// says so.
func TestAResumeNoteNamingNoOpenFindingWaivesNothing(t *testing.T) {
	t.Parallel()
	f, _ := resumeFixture(t)
	stallHeld(t, f)
	recordReview(t, f, review.Finding{Severity: review.MustFix, File: "api.go", Summary: "500 on an empty list"},
		review.Finding{Severity: review.MustFix, File: "ci.yml", Summary: "CI change"})
	got, err := f.b.Resume(context.Background(), api.Latest, "DEV-31", api.ResumeOptions{Note: "waive the one in main.go", By: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Waived, "nothing was waived") || !strings.Contains(got.Waived, "api.go") {
		t.Errorf("Waived = %q, want nothing waived and the open findings named", got.Waived)
	}
	if ws, _ := f.st.ReviewWaivers(context.Background(), "DEV-31"); len(ws) != 0 {
		t.Errorf("waivers = %+v, want none", ws)
	}
}
