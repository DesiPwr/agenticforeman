package app

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

const cartQuestion = `{"answered": [], "questions": [{"id": "Q1", "question": "Do carts expire?", "owner": "product",
	"options": ["yes", "no"], "recommended": 1, "clauses": ["shop@v1.0#1.s1"]}]}`

// An older version never drafted, superseded by a newer one that was,
// shows as superseded in History, is never drafted when its last question
// is answered, and leaves the epic ready to build once the newer one's
// tickets are created.
func TestAnUndraftedVersionSupersededByADraftedOneLeavesTheEpicReadyToBuild(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, cartQuestion)
	e := f.start(t)
	if e.Stage != api.EpicWaiting {
		t.Fatalf("epic = %+v; want v1.0 waiting on its question", e.EpicRow)
	}
	old := e.Questions[0].ID
	writes := shopWrites(noQuestions)
	for k, v := range writes[intake.RoleDraft] {
		writes[intake.RoleDraft][k] = strings.ReplaceAll(v, "shop@v1.0", "shop@v1.1")
	}
	f.agents.writes = writes
	publishDoc(t, f.origin, shopV11)
	checkNow(t, f.b)

	if _, err := f.b.AnswerDecision(context.Background(), old, api.AnswerOptions{Option: "no", By: "ann"}); err != nil {
		t.Fatal(err)
	}
	f.b.wg.Wait()
	f.approveAll(t)

	e = f.epic(t)
	if e.Stage != api.EpicReadyToBuild || e.Created != 2 || e.Open != 0 || len(e.Questions) != 0 {
		t.Errorf("epic = %+v, questions %+v; want ready to build with v1.1's two tickets", e.EpicRow, e.Questions)
	}
	for _, d := range e.Drafts {
		if d.Version == "1.0" {
			t.Errorf("v1.0 was drafted (%s); a superseded version never is", d.ID)
		}
	}
	if len(e.Versions) != 2 || e.Versions[0].Stage != api.IntakeSuperseded || e.Versions[1].Stage == api.IntakeSuperseded {
		t.Errorf("versions = %+v; want v1.0 superseded and v1.1 not", e.Versions)
	}
	st, err := f.b.IntakeStatus(context.Background(), e.Versions[0].ID)
	if err != nil || st.Stage != api.IntakeSuperseded {
		t.Errorf("v1.0 status = %+v, %v; want superseded, so drafting is not offered", st, err)
	}
}

// The stage reads drafting only while a review or drafting job runs: the
// latest version reviewed and answered but with no job running waits.
func TestEpicStageIsDraftingOnlyWhileAJobRuns(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		stage string
		want  string
	}{
		{"drafting job", api.IntakeDrafting, api.EpicDrafting},
		{"review job", api.IntakeReviewing, api.EpicReviewing},
		{"answered, no job", api.IntakeReady, api.EpicWaiting},
		{"superseded", api.IntakeSuperseded, api.EpicTicketsCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var e api.Epic
			var tl epicTally
			tl.note(store.IntakeDoc{}, api.IntakeStatus{Stage: tt.stage}, true, &e)
			if got := epicStage(e, tl, 1); got != tt.want {
				t.Errorf("stage = %q; want %q", got, tt.want)
			}
		})
	}
}
