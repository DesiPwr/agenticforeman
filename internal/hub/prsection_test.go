package hub

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A builder writes a section of its ticket's pull request
// description, which afm keeps for the next push; writing it again
// replaces it.
func TestABuilderSetsASectionOfItsPullRequestDescription(t *testing.T) {
	f := newFixture(t)
	b := f.server(t, RoleBuilder, BuilderName("XY-4075"), "XY-4075")
	call(t, b, "pr_section", `{"heading":"Tickets to file","markdown":"- decision 12"}`)
	call(t, b, "pr_section", `{"heading":"Tickets to file","markdown":"- XY-4100: export statements"}`)
	got, err := f.st.PRSections(context.Background(), "XY-4075")
	if err != nil {
		t.Fatal(err)
	}
	want := store.PRSection{RunID: f.run.ID, TicketKey: "XY-4075", Heading: "Tickets to file", Markdown: "- XY-4100: export statements"}
	if len(got) != 1 || got[0] != want {
		t.Errorf("sections = %+v, want %+v", got, want)
	}
}

// a section's text holding a heading of level one or two would
// start a section of its own, which a later write cannot replace and so
// repeats; it is refused, naming the heading. Deeper headings are fine.
func TestPRSectionRefusesTextThatStartsAnotherSection(t *testing.T) {
	f := newFixture(t)
	b := f.server(t, RoleBuilder, BuilderName("XY-4075"), "XY-4075")
	callFails(t, b, "pr_section", `{"heading":"Staging plan","markdown":"steps\n\n## Fix\n\nthe fix"}`, "Fix")
	callFails(t, b, "pr_section", `{"heading":"Staging plan","markdown":"# Fix"}`, "Fix")
	call(t, b, "pr_section", `{"heading":"Staging plan","markdown":"steps\n\n### Detail\n\nmore"}`)
	got, _ := f.st.PRSections(context.Background(), "XY-4075")
	if len(got) != 1 || got[0].Markdown != "steps\n\n### Detail\n\nmore" {
		t.Errorf("sections = %+v, want only the one with a level-three heading", got)
	}
}

// A builder cannot write afm's own sections, nor an empty one, and only
// a builder on a ticket writes sections at all.
func TestPRSectionRefusesAfmsOwnSectionsAndOtherRoles(t *testing.T) {
	f := newFixture(t)
	b := f.server(t, RoleBuilder, BuilderName("XY-4075"), "XY-4075")
	callFails(t, b, "pr_section", `{"heading":"Acceptance criteria","markdown":"* none"}`, "afm writes")
	callFails(t, b, "pr_section", `{"heading":"summary","markdown":"x"}`, "afm writes")
	callFails(t, b, "pr_section", `{"heading":"Tickets to file"}`, "markdown")
	callFails(t, b, "pr_section", `{"markdown":"x"}`, "heading")
	callFails(t, f.server(t, RoleQA, "qa-XY-4075", "XY-4075"), "pr_section", `{"heading":"Notes","markdown":"x"}`, "refused")
	if got, _ := f.st.PRSections(context.Background(), "XY-4075"); len(got) != 0 {
		t.Errorf("sections = %+v, want none written", got)
	}
}
