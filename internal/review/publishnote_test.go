package review

import (
	"context"
	"strings"
	"testing"
)

// published is a stand-in for the body afm composes from the builder's
// summary, so a test can tell it reached the gate's agents.
func published(_ context.Context, summary string) string {
	return "Ticket: DEV-26\n\n## Summary\n\n" + summary + "\n\n## afm section"
}

// The gate runs before afm pushes and opens or updates the pull request, so
// QA and the reviewer are told that, and given the text afm will publish to
// judge the pull request's text by.
func TestGateIsToldItPublishesAfter(t *testing.T) {
	cases := []struct {
		name string
		pr   int
		want []string
	}{
		{name: "open pull request behind the worktree", pr: 7,
			want: []string{"#7", "behind this worktree is expected", "afm writes the summary below"}},
		{name: "no pull request yet", pr: 0,
			want: []string{"No pull request is open yet"}},
	}
	common := []string{
		"only after this gate passes",
		"not against the body on GitHub",
		"never must-fix",
		"## Summary\n\nAdds the widget.\n\n## afm section",
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, skill := range []string{"", "rt:branch-review"} {
				for who, p := range publishPrompts(t, skill, tc.pr) {
					assertHas(t, skill+" "+who, p, append(tc.want, common...))
				}
			}
		})
	}
}

// publishPrompts runs a gate, with skill as its review skill when set, on
// a ticket with pull request pr open (0 for none), and gives the prompts
// QA and the reviewer started with.
func publishPrompts(t *testing.T, skill string, pr int) map[string]string {
	t.Helper()
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	g := gate(t, agents, passing())
	if skill != "" {
		var events []Recorded
		agents.reviews = []string{skillOK}
		g = skillGate(t, agents, skill, &events)
	}
	i := in(t)
	i.PR, i.Summary, i.Published = pr, "Adds the widget.", published
	if _, err := g.Run(context.Background(), i); err != nil {
		t.Fatalf("Run: %v", err)
	}
	prompts := map[string]string{"reviewer": agents.starts[0].Prompt}
	if skill == "" {
		prompts["QA"] = agents.qaStarts[0].Prompt
	}
	return prompts
}

// assertHas checks the prompt has each of want.
func assertHas(t *testing.T, who, prompt string, want []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(prompt, w) {
			t.Errorf("%s prompt lacks %q:\n%s", who, w, prompt)
		}
	}
}

// A builder's fix round reports a new summary: the next round is shown it,
// and the outcome carries it for afm to publish.
func TestFixRoundSummaryIsWhatIsPublished(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{mustFix, clean}, fixSummary: "Adds the widget, with the required line."}
	i := in(t)
	i.Summary, i.Published = "Adds the widget.", published
	out, err := gate(t, agents, passing()).Run(context.Background(), i)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed {
		t.Fatalf("gate did not pass: %+v", out)
	}
	if want := "## Summary\n\nAdds the widget, with the required line."; !strings.Contains(agents.starts[1].Prompt, want) {
		t.Errorf("second review prompt lacks %q:\n%s", want, agents.starts[1].Prompt)
	}
	if out.Summary != agents.fixSummary {
		t.Errorf("Outcome.Summary = %q, want %q", out.Summary, agents.fixSummary)
	}
	if fix := agents.resumes[0].Prompt; !strings.Contains(fix, "pull request's summary") {
		t.Errorf("fix prompt does not say its report's summary is published:\n%s", fix)
	}
}

// A fix round that reports no summary keeps the one afm had.
func TestFixRoundWithoutSummaryKeepsTheLast(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{mustFix, clean}}
	i := in(t)
	i.Summary = "Adds the widget."
	out, err := gate(t, agents, passing()).Run(context.Background(), i)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Summary != "Adds the widget." {
		t.Errorf("Outcome.Summary = %q, want the first summary", out.Summary)
	}
	if !strings.Contains(agents.starts[1].Prompt, "Adds the widget.") {
		t.Errorf("without Published the summary itself is shown:\n%s", agents.starts[1].Prompt)
	}
}
