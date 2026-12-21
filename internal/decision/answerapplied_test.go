package decision

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// a resume past an open decision answers it with its recommended
// option as applied, records the answer and tells the asker, like any
// answer, and no run applies it again.
func TestAnswerAsAppliedTakesTheRecommendedOption(t *testing.T) {
	st, run := openStore(t)
	ctx := context.Background()
	d, err := File(ctx, st, run44(run.ID))
	if err != nil {
		t.Fatal(err)
	}
	got, err := AnswerAsApplied(ctx, st, d.ID, "ana resumed DEV-138 past this decision", "ana")
	if err != nil {
		t.Fatalf("AnswerAsApplied: %v", err)
	}
	if got.Answer != 1 || got.AppliedAt.IsZero() || got.AnsweredBy != "ana" {
		t.Errorf("answered = %+v, want option 1, applied, by ana", got)
	}
	if !hasKind(kinds(t, st, run.ID), EventAnswered) {
		t.Error("no decision_answered event recorded")
	}
	msgs, err := st.Inbox(ctx, run.ID, "architect")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0].Body, "ana resumed DEV-138") {
		t.Errorf("the asker was told %+v, want the answer with the resume's note", msgs)
	}
	if _, err := AnswerAsApplied(ctx, st, d.ID, "again", "bo"); err == nil {
		t.Error("a second answer accepted, want refused")
	}
}

func hasKind(evs []store.Event, kind string) bool {
	for _, e := range evs {
		if e.Kind == kind {
			return true
		}
	}
	return false
}
