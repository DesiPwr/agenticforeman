package ship

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

var toFile = Section{Heading: "Tickets to file", Markdown: "- XY-4100: export statements"}

// Body is the description Publish opens a pull request with, so the review
// gate is shown the text afm will publish.
func TestBodyIsWhatPublishOpensWith(t *testing.T) {
	p, _, host, _ := setup(t)
	w := work
	w.Sections = []Section{toFile}
	w.Follows = 3
	if _, err := p.Publish(context.Background(), ticket, w); err != nil {
		t.Fatal(err)
	}
	if got, want := Body(ticket, w), host.created[0].Body; got != want {
		t.Errorf("Body =\n%s\nwant what Publish opened with:\n%s", got, want)
	}
}

// A new pull request carries the builder's sections after afm's own.
func TestPublishWritesTheBuildersSectionsIntoANewPullRequest(t *testing.T) {
	p, _, host, _ := setup(t)
	w := work
	w.Sections = []Section{toFile}
	if _, err := p.Publish(context.Background(), ticket, w); err != nil {
		t.Fatal(err)
	}
	body := host.created[0].Body
	for _, want := range []string{"## Summary", "## Acceptance criteria", "## Tickets to file\n\n- XY-4100: export statements"} {
		if !strings.Contains(body, want) {
			t.Errorf("PR body lacks %q:\n%s", want, body)
		}
	}
	if strings.Index(body, "## Tickets to file") < strings.Index(body, "## Acceptance criteria") {
		t.Errorf("the builder's section comes before afm's own:\n%s", body)
	}
}

// A push to an open pull request writes the builder's
// sections into its description, replacing one of the same heading and
// adding a new one, and keeps afm's own sections as they were.
func TestPublishToAnOpenPullRequestSetsTheBuildersSections(t *testing.T) {
	const open = "Ticket: [DEV-27](u)\n\n## Summary\n\nBuilt it.\n\n## Acceptance criteria\n\n* A PR is opened\n\n## Tickets to file\n\n- decision 12\n\n## Notes\n\nold notes\n"
	tests := []struct {
		name     string
		sections []Section
		want     []string
		gone     []string
	}{
		{name: "replaced", sections: []Section{toFile},
			want: []string{"## Tickets to file\n\n- XY-4100: export statements\n\n## Notes\n\nold notes"}, gone: []string{"decision 12"}},
		{name: "added", sections: []Section{{Heading: "Follow-ups", Markdown: "None."}},
			want: []string{"- decision 12", "## Notes\n\nold notes\n\n## Follow-ups\n\nNone."}},
		{name: "heading matched whatever its case", sections: []Section{{Heading: "tickets TO file", Markdown: "- XY-4100"}},
			want: []string{"## tickets TO file\n\n- XY-4100"}, gone: []string{"decision 12"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _, host, _ := setup(t)
			host.open[work.Branch] = github.PR{Number: 7, Draft: true}
			host.bodies[7] = open
			w := work
			w.Summary, w.Sections = "Built it.", tt.sections
			if _, err := p.Publish(context.Background(), ticket, w); err != nil {
				t.Fatal(err)
			}
			assertBody(t, host.bodies[7], append([]string{"Ticket: [DEV-27](u)", "## Summary\n\nBuilt it.", "## Acceptance criteria\n\n* A PR is opened"}, tt.want...), tt.gone)
			if _, err := p.Publish(context.Background(), ticket, w); err != nil {
				t.Fatal(err)
			}
			if host.edits != 1 {
				t.Errorf("edits = %d, want 1: a description already right is left alone", host.edits)
			}
		})
	}
}

// assertBody checks body has each of want and none of gone.
func assertBody(t *testing.T, body string, want, gone []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("PR body lacks %q:\n%s", w, body)
		}
	}
	for _, g := range gone {
		if strings.Contains(body, g) {
			t.Errorf("PR body still has %q:\n%s", g, body)
		}
	}
}

// a push to an open pull request writes the builder's latest
// summary, with afm's sections that go with it, over the old one, keeping
// the criteria and the builder's sections, as the review gate was shown it.
// A push with no summary keeps the one there.
func TestPublishToAnOpenPullRequestWritesTheSummary(t *testing.T) {
	const open = "Ticket: [DEV-27](u)\n\n## Summary\n\nBuilt it.\n\n## Checked at the CI step\n\n- old step\n\n" +
		"## Acceptance criteria\n\n* A PR is opened\n\n## Tickets to file\n\n- decision 12\n"
	p, _, host, _ := setup(t)
	host.open[work.Branch] = github.PR{Number: 7, Draft: true}
	host.bodies[7] = open
	w := work
	w.Summary = "Built it, with the required line.\n\n## Tooling changes\n\n- Makefile: allowed"
	if _, err := p.Publish(context.Background(), ticket, w); err != nil {
		t.Fatal(err)
	}
	want := "Ticket: [DEV-27](u)\n\n## Summary\n\nBuilt it, with the required line.\n\n## Tooling changes\n\n- Makefile: allowed\n\n" +
		"## Acceptance criteria\n\n* A PR is opened\n\n## Tickets to file\n\n- decision 12\n"
	if host.bodies[7] != want {
		t.Errorf("body =\n%s\nwant\n%s", host.bodies[7], want)
	}
	w.Summary = ""
	if _, err := p.Publish(context.Background(), ticket, w); err != nil {
		t.Fatal(err)
	}
	if host.bodies[7] != want || host.edits != 1 {
		t.Errorf("a push with no summary changed the body (%d edits):\n%s", host.edits, host.bodies[7])
	}
}

// A body afm did not write, with no criteria heading to end its summary,
// gets the summary at the top rather than nowhere.
func TestWithSummary(t *testing.T) {
	tests := []struct{ name, body, want string }{
		{name: "no summary heading", body: "## Acceptance criteria\n\n* x\n", want: "## Summary\n\nNew.\n\n## Acceptance criteria\n\n* x\n"},
		{name: "no criteria heading", body: "## Summary\n\nOld.\n\n## Notes\n\nkept\n", want: "## Summary\n\nNew.\n\n## Notes\n\nkept\n"},
		{name: "empty body", body: "", want: "## Summary\n\nNew.\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := withSummary(tt.body, "New."); got != tt.want {
				t.Errorf("withSummary =\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}

// A builder's section never replaces afm's own, which afm alone writes.
func TestABuildersSectionCannotReplaceAfmsOwn(t *testing.T) {
	p, _, host, _ := setup(t)
	const open = "## Summary\n\nBuilt it.\n\n## Acceptance criteria\n\n* A PR is opened\n"
	host.open[work.Branch] = github.PR{Number: 7, Draft: true}
	host.bodies[7] = open
	w := work
	w.Summary, w.Sections = "Built it.", []Section{{Heading: "Acceptance criteria", Markdown: "* nothing"}}
	if _, err := p.Publish(context.Background(), ticket, w); err != nil {
		t.Fatal(err)
	}
	if host.bodies[7] != open || host.edits != 0 {
		t.Errorf("body = %q after %d edits, want it left as it was", host.bodies[7], host.edits)
	}
}

// A push with no sections and the summary already there leaves an open
// pull request's description alone.
func TestPublishWithoutSectionsLeavesTheDescription(t *testing.T) {
	p, _, host, _ := setup(t)
	host.open[work.Branch] = github.PR{Number: 7, Draft: true}
	host.bodies[7] = "## Summary\n\nBuilt it.\n"
	w := work
	w.Summary = "Built it."
	if _, err := p.Publish(context.Background(), ticket, w); err != nil {
		t.Fatal(err)
	}
	if host.edits != 0 {
		t.Errorf("edits = %d, want none", host.edits)
	}
}

// the description follows the ticket's criteria and the builder's
// sections without a push, keeping the rest; one already right is left.
func TestDescribeRewritesTheCriteriaAndSectionsWithoutAPush(t *testing.T) {
	const open = "Ticket: [DEV-27](u)\n\n## Summary\n\nBuilt it.\n\n## Acceptance criteria\n\n* A PR is opened\n\n## Notes\n\nold notes\n"
	p, _, host, _ := setup(t)
	host.bodies[7] = open
	tk := ticket
	tk.Description = "Do it.\n\n## Acceptance criteria\n\n* A PR is opened\n* Its body is kept up to date\n"
	changed, err := p.Describe(context.Background(), tk, 7, []Section{toFile})
	if err != nil || !changed {
		t.Fatalf("Describe = %v, %v; want a change", changed, err)
	}
	assertBody(t, host.bodies[7], []string{"## Summary\n\nBuilt it.", "## Acceptance criteria\n\n* A PR is opened\n* Its body is kept up to date\n\n## Notes",
		"## Tickets to file\n\n- XY-4100"}, nil)
	if changed, err = p.Describe(context.Background(), tk, 7, []Section{toFile}); err != nil || changed {
		t.Errorf("Describe again = %v, %v; want no change", changed, err)
	}
	if host.edits != 1 {
		t.Errorf("edits = %d, want 1", host.edits)
	}
}

// Setting a section the description holds three
// times over leaves one copy, where the first was, and keeps the sections
// between the copies.
func TestASectionRepeatedThreeTimesIsRewrittenToOneCopy(t *testing.T) {
	const open = "## Summary\n\nBuilt it.\n\n## Fix\n\nold fix 1\n\n## Notes\n\nkept notes\n\n## Fix\n\nold fix 2\n\n" +
		"## After merge\n\nkept after\n\n## fix\n\nold fix 3\n"
	got := WithSections(open, []Section{{Heading: "Fix", Markdown: "the fix"}})
	want := "## Summary\n\nBuilt it.\n\n## Fix\n\nthe fix\n\n## Notes\n\nkept notes\n\n## After merge\n\nkept after\n"
	if got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
	if r := RepeatedHeadings(got); len(r) != 0 {
		t.Errorf("RepeatedHeadings = %v, want none", r)
	}
}

func TestRepeatedHeadings(t *testing.T) {
	tests := []struct {
		body string
		want []string
	}{
		{body: "## A\n\nx\n\n## B\n\ny\n", want: nil},
		{body: "## A\n\nx\n\n## B\n\n## a\n\n## B\n\n## B\n", want: []string{"A", "B"}},
		{body: "# A\n\n## A\n\n### A\n", want: nil},
	}
	for _, tt := range tests {
		got := RepeatedHeadings(tt.body)
		if strings.Join(got, "|") != strings.Join(tt.want, "|") {
			t.Errorf("RepeatedHeadings(%q) = %v, want %v", tt.body, got, tt.want)
		}
	}
}

// after each rewrite afm reads the description back and says
// which headings still repeat, so nobody takes it for clean.
func TestDescribeSaysWhichHeadingsStillRepeat(t *testing.T) {
	p, _, host, _ := setup(t)
	host.bodies[7] = "## Notes\n\none\n\n## Notes\n\ntwo\n"
	_, err := p.Describe(context.Background(), ticket, 7, []Section{toFile})
	if err == nil || !strings.Contains(err.Error(), `"Notes"`) {
		t.Fatalf("Describe err = %v, want one naming the repeated Notes heading", err)
	}
	if !strings.Contains(host.bodies[7], "## Tickets to file") {
		t.Errorf("the builder's section was not written:\n%s", host.bodies[7])
	}
}

// a push that writes the builder's sections warns of headings the
// description still repeats.
func TestPublishWarnsOfRepeatedHeadings(t *testing.T) {
	p, _, host, _ := setup(t)
	var warned []string
	p.cfg.Warn = func(_ context.Context, _, text string) { warned = append(warned, text) }
	host.open[work.Branch] = github.PR{Number: 7, Draft: true}
	host.bodies[7] = "## Notes\n\none\n\n## Notes\n\ntwo\n"
	w := work
	w.Sections = []Section{toFile}
	if _, err := p.Publish(context.Background(), ticket, w); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(warned, "\n"), `"Notes"`) {
		t.Errorf("warnings = %q, want one naming the repeated Notes heading", warned)
	}
}

// A description whose criteria already match is not rewritten for spacing.
func TestDescribeLeavesMatchingCriteria(t *testing.T) {
	p, _, host, _ := setup(t)
	host.bodies[7] = "## Acceptance criteria\n\n* A PR is opened\n"
	tk := ticket
	tk.Description = "## Acceptance criteria\n* A PR is opened\n\n"
	if changed, err := p.Describe(context.Background(), tk, 7, nil); err != nil || changed {
		t.Errorf("Describe = %v, %v; want no change", changed, err)
	}
}
