package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
)

// blockedPlan makes the fixture run's plan one where DEV-31 depends on
// DEV-28, sharing no surface with it.
func blockedPlan(t *testing.T, f *backendFixture) {
	t.Helper()
	body, err := json.Marshal(plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-28"}, {Key: "DEV-31", DependsOn: []string{"DEV-28"}},
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SavePlan(context.Background(), f.run.ID, string(body)); err != nil {
		t.Fatal(err)
	}
}

// afm merge --yes says why it will not merge, as the operator sees it, and
// asks GitHub to merge nothing: CI red, no approval, a red base branch and
// a blocker not yet merged.
func TestAfmMergeRefusalsSayWhy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		fixture func(t *testing.T) *backendFixture
		key     string
		setup   func(t *testing.T, f *backendFixture)
		want    string
	}{
		{name: "CI red", fixture: mergeFixture, key: "DEV-28", want: "CI failed: test",
			setup: func(_ *testing.T, f *backendFixture) {
				f.prs.set(func(p *fakePRs) {
					p.checks = map[string]github.Checks{"h8": {Total: 2, Failing: []string{"test"}}}
					pr := p.pulls[8]
					pr.MergeState = "unstable"
					p.pulls[8] = pr
				})
			}},
		{name: "not approved", fixture: mergeFixture, key: "DEV-28", want: "another approval on GitHub",
			setup: func(_ *testing.T, f *backendFixture) { f.prs.setDecision(8, "REVIEW_REQUIRED") }},
		{name: "base branch red", fixture: baseFixture, key: "DEV-31", want: "main is red",
			setup: func(_ *testing.T, f *backendFixture) { f.prs.set(func(p *fakePRs) { redTip(p, "h8") }) }},
		{name: "an unmerged blocker", fixture: mergeFixture, key: "DEV-31", want: "DEV-28 blocks it and has not merged",
			setup: blockedPlan},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := tc.fixture(t)
			tc.setup(t, f)
			code, out, errOut := runAfm(t, f.b, "merge", "--yes", tc.key)
			afmSays(t, "merge --yes "+tc.key, code, out, errOut, 1, tc.want)
			if len(f.prs.merges) != 0 {
				t.Fatalf("afm merge asked GitHub to merge %v; want no merge call", f.prs.merges)
			}
		})
	}
}
