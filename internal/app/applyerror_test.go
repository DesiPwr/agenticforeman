package app

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// A decision reopened because its chosen option's tracker changes failed
// says why in the inbox and the API.
func TestInboxSaysWhyApplyingADecisionFailed(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	d := fileRun44(t, f.st, f.run.ID)
	if _, err := f.st.AnswerPersonDecision(ctx, d.ID, 1, "", "Naresh"); err != nil {
		t.Fatal(err)
	}
	why := "applying option 1 in the tracker failed: linear is down"
	if err := f.st.ReopenPersonDecision(ctx, d.ID, why); err != nil {
		t.Fatal(err)
	}
	items, err := f.b.Inbox(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if text := decisionItem(t, items, d.ID).Text; !strings.Contains(text, why) {
		t.Errorf("decision's text = %q, want why applying it failed", text)
	}
	got, err := f.b.Decision(ctx, d.ID)
	if err != nil || got.ApplyError != why {
		t.Errorf("Decision = %+v, %v; want the apply error in the API", got, err)
	}
}
