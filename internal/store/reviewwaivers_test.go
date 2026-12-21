package store

import (
	"context"
	"testing"
)

// A ticket's waivers are kept per ticket, across runs, oldest first, and
// the same waiver kept twice is kept once.
func TestReviewWaiversAreKeptPerTicket(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	ci := ReviewWaiver{RunID: 3, TicketKey: "DEV-427", File: ".github/workflows/ci.yml", Rule: "tooling/CI config/no-reason",
		Summary: "CI change not asked for", Note: "keep it", By: "naresh", Via: "decision 7"}
	first, err := s.AddReviewWaiver(ctx, ci)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == 0 || first.CreatedAt.IsZero() {
		t.Errorf("stored waiver = %+v, want an id and a time", first)
	}
	again, err := s.AddReviewWaiver(ctx, ReviewWaiver{TicketKey: ci.TicketKey, File: ci.File, Rule: ci.Rule, Summary: ci.Summary,
		Note: "other note", By: "someone", Via: "resume"})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID || again.Note != "keep it" {
		t.Errorf("second add = %+v, want the first waiver as kept", again)
	}
	api := ReviewWaiver{TicketKey: "DEV-427", File: "api.go", Summary: "500 on empty list", By: "naresh", Via: "resume"}
	if _, err := s.AddReviewWaiver(ctx, api); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddReviewWaiver(ctx, ReviewWaiver{TicketKey: "DEV-1", Summary: "x", By: "n", Via: "resume"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReviewWaivers(ctx, "DEV-427")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].File != ci.File || got[0].By != "naresh" || got[0].Via != "decision 7" || got[0].RunID != 3 || got[1].File != "api.go" {
		t.Errorf("waivers = %+v, want the CI one then the API one", got)
	}
	none, err := s.ReviewWaivers(ctx, "DEV-2")
	if err != nil || len(none) != 0 {
		t.Errorf("waivers of a ticket with none = %+v, %v", none, err)
	}
}

func TestReviewWaiverNeedsItsFields(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	full := ReviewWaiver{TicketKey: "DEV-427", Summary: "s", By: "n", Via: "resume"}
	for name, edit := range map[string]func(*ReviewWaiver){
		"ticket":  func(w *ReviewWaiver) { w.TicketKey = " " },
		"summary": func(w *ReviewWaiver) { w.Summary = "" },
		"by":      func(w *ReviewWaiver) { w.By = "" },
		"via":     func(w *ReviewWaiver) { w.Via = "" },
	} {
		w := full
		edit(&w)
		if _, err := s.AddReviewWaiver(context.Background(), w); err == nil {
			t.Errorf("a waiver with no %s was kept", name)
		}
	}
	if got, _ := s.ReviewWaivers(context.Background(), "DEV-427"); len(got) != 0 {
		t.Errorf("waivers = %+v, want none kept", got)
	}
}
