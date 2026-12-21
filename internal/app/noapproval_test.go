package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A repo whose branch rules need no review gives no review
// decision, so a green, mergeable pull request there is ready to merge
// with no approval, and Home lists it as one.
func TestAGreenPullRequestWhereNoReviewIsNeededIsAMergeItemOnHome(t *testing.T) {
	t.Parallel()
	for _, state := range []string{store.RunRunning, "finished", "stopped"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			f := reviewFixture(t)
			if err := f.st.SetRunState(context.Background(), f.run.ID, state); err != nil {
				t.Fatal(err)
			}
			f.prs.setDecision(8, "")
			f.prs.approval = github.Approval{}
			f.prs.checks = map[string]github.Checks{"sha8": {Total: 2}}
			p := f.prs.pulls[8]
			p.MergeState = "clean"
			f.prs.pulls[8] = p
			c := homeCard(t, home(t, f.b), f.run.Epic)
			i := slices.IndexFunc(c.NeedsMe.Items, func(n api.NeedItem) bool { return n.PR == 8 })
			if i < 0 || c.NeedsMe.Items[i].Kind != api.NeedMerge {
				t.Fatalf("needs me = %+v, want #8 ready to merge", c.NeedsMe)
			}
			// afm status says the same: the ticket reads as ready.
			st, err := f.b.RunStatus(context.Background(), api.RunRef(f.run.ID))
			if err != nil {
				t.Fatal(err)
			}
			if row := statusRow(st.Text, "DEV-28"); !slices.Contains(row, "ready") || slices.Contains(row, "review") {
				t.Errorf("status row of DEV-28 = %q, want it ready, not review:\n%s", row, st.Text)
			}
		})
	}
}

// Where the branch rules do want a review and none came, Home asks for the
// approval on GitHub, and afm status still reads review.
func TestAGreenPullRequestWaitingOnARequiredApprovalIsAReviewItem(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	f.prs.checks = map[string]github.Checks{"sha8": {Total: 2}}
	c := homeCard(t, home(t, f.b), f.run.Epic)
	i := slices.IndexFunc(c.NeedsMe.Items, func(n api.NeedItem) bool { return n.PR == 8 })
	if i < 0 || c.NeedsMe.Items[i].Kind != api.NeedReview || !strings.Contains(c.NeedsMe.Items[i].Text, "approval on GitHub") {
		t.Fatalf("needs me = %+v, want #8 waiting on approval on GitHub", c.NeedsMe)
	}
	st, err := f.b.RunStatus(context.Background(), api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if row := statusRow(st.Text, "DEV-28"); !slices.Contains(row, "review") {
		t.Errorf("status row of DEV-28 = %q, want review:\n%s", row, st.Text)
	}
}

// statusRow is the fields of key's row in afm status's ticket table.
func statusRow(text, key string) []string {
	for line := range strings.Lines(text) {
		if fs := strings.Fields(line); len(fs) > 1 && fs[0] == key {
			return fs
		}
	}
	return nil
}
