package store

import (
	"context"
	"slices"
	"testing"
)

// A builder's sections of its pull request's description are kept per
// ticket in the order first written; writing one of the same heading,
// whatever its case, replaces its text and the run that wrote it.
func TestPRSectionsAreSetPerTicketAndReplacedByHeading(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	var runs []int64
	for range 2 {
		r, err := s.CreateRun(ctx, Run{Epic: "DEV-10", StartedBy: "n", State: RunFinished, Repo: "o/r"})
		if err != nil {
			t.Fatal(err)
		}
		runs = append(runs, r.ID)
	}
	for _, sec := range []PRSection{
		{RunID: runs[0], TicketKey: "XY-4075", Heading: "Tickets to file", Markdown: "- decision 12"},
		{RunID: runs[0], TicketKey: "XY-4075", Heading: "Follow-ups", Markdown: "None."},
		{RunID: runs[1], TicketKey: "XY-4075", Heading: "tickets to file", Markdown: "- XY-4100"},
		{RunID: runs[0], TicketKey: "XY-4080", Heading: "Notes", Markdown: "other ticket"},
	} {
		if err := s.SetPRSection(ctx, sec); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.PRSections(ctx, "XY-4075")
	if err != nil {
		t.Fatal(err)
	}
	want := []PRSection{
		{RunID: runs[1], TicketKey: "XY-4075", Heading: "tickets to file", Markdown: "- XY-4100"},
		{RunID: runs[0], TicketKey: "XY-4075", Heading: "Follow-ups", Markdown: "None."},
	}
	if !slices.Equal(got, want) {
		t.Errorf("PRSections = %+v, want %+v", got, want)
	}
	if none, err := s.PRSections(ctx, "XY-1"); err != nil || len(none) != 0 {
		t.Errorf("PRSections of a ticket with none = %+v, %v; want none", none, err)
	}
	for _, bad := range []PRSection{{RunID: runs[0], Heading: "x", Markdown: "y"}, {RunID: runs[0], TicketKey: "XY-1", Markdown: "y"},
		{RunID: runs[0], TicketKey: "XY-1", Heading: "x"}} {
		if err := s.SetPRSection(ctx, bad); err == nil {
			t.Errorf("SetPRSection(%+v) = nil, want a refusal", bad)
		}
	}
}
