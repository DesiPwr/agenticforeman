package app

import (
	"context"
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// An operator marks an answer they carried out by hand applied: afm keeps
// who and when, and refuses one still open or marked already.
func TestMarkingADecisionAppliedByHand(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	d := fileRun44(t, f.st, f.run.ID)
	if _, err := f.b.MarkDecisionApplied(ctx, d.ID, api.AppliedOptions{By: "Naresh"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("marking an open decision = %v, want a conflict", err)
	}
	if _, err := f.st.AnswerPersonDecision(ctx, d.ID, 1, "", "Naresh"); err != nil {
		t.Fatal(err)
	}
	got, err := f.b.MarkDecisionApplied(ctx, d.ID, api.AppliedOptions{By: "Naresh", Note: "moved it in Jira"})
	if err != nil {
		t.Fatalf("MarkDecisionApplied: %v", err)
	}
	if got.AppliedAt.IsZero() || got.AppliedBy != "Naresh" || got.AppliedNote != "moved it in Jira" {
		t.Errorf("marked = applied %v by %q (%q), want a time, Naresh and the note", got.AppliedAt, got.AppliedBy, got.AppliedNote)
	}
	if again, err := f.b.Decision(ctx, d.ID); err != nil || again.AppliedBy != "Naresh" {
		t.Errorf("Decision = %+v, %v; want it marked by Naresh", again, err)
	}
	if _, err := f.b.MarkDecisionApplied(ctx, d.ID, api.AppliedOptions{By: "Ann"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("marking it twice = %v, want a conflict", err)
	}
	if _, err := f.b.MarkDecisionApplied(ctx, 9999, api.AppliedOptions{By: "Ann"}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("marking an unknown decision = %v, want not found", err)
	}
}
