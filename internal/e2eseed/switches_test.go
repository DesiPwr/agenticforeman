package e2eseed

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The switches fixture leaves each pull request an earlier run left open:
// two afm reviewed clean, for a new run to take up and watch CI on, and one
// waiting on review whose reviewers were asked long ago, for the sweep.
func TestSeedSwitchesLeavesEarlierPullRequests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	if err := SeedSwitches(ctx, path, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for key, pr := range SwitchPRs {
		tk, err := st.LatestTicketInAnotherRun(ctx, 0, key)
		if err != nil || tk.State != scheduler.StateReview || tk.PR != pr || tk.Branch == "" {
			t.Errorf("%s = %+v, %v; want in review on PR %d with its branch", key, tk, err, pr)
			continue
		}
		if key == ReaskTicket {
			continue
		}
		evs, err := st.ListSubjectEvents(ctx, tk.RunID, key, review.EventReviewFindings)
		if err != nil || len(evs) != 1 {
			t.Errorf("%s's afm reviews = %+v, %v; want one clean review", key, evs, err)
		}
	}
	tk, err := st.LatestTicketInAnotherRun(ctx, 0, ReaskTicket)
	if err != nil {
		t.Fatal(err)
	}
	waits, err := st.PRWaits(ctx, tk.RunID)
	if err != nil {
		t.Fatal(err)
	}
	w := waits[ReaskTicket]
	if w.Kind != store.PRWaitReview || len(w.Asked) != 1 || time.Since(w.AskedAt) < time.Hour {
		t.Errorf("%s's wait = %+v; want waiting on review, its reviewer asked over an hour ago", ReaskTicket, w)
	}
}

func TestSeedSwitchesNeedsAStoreAndARepo(t *testing.T) {
	t.Parallel()
	if err := SeedSwitches(context.Background(), "", "acme/widgets"); err == nil {
		t.Error("seeding no store succeeded")
	}
}
