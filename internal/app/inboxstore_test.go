package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// noteApproval records, as afm's last read of GitHub left it, that key's
// pull request pr in run waits only on a person's approval.
func noteApproval(t *testing.T, st *store.Store, run int64, key string, pr int, url string) {
	t.Helper()
	read := store.PRRead{Review: merge.ReviewRequired, Title: "feat: " + key, URL: url}
	if _, err := st.NotePRWaitRead(context.Background(), run, key, pr, "sha", store.PRWaitReview, "approval on GitHub", read); err != nil {
		t.Fatal(err)
	}
}

// The inbox answers from afm's records within a second however long
// GitHub takes: a read that cannot finish goes on in the background.
func TestInboxAnswersFromTheStoreWithGitHubUnreachable(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	noteApproval(t, f.st, f.run.ID, "DEV-28", 8, "https://github.com/o/r/pull/8")
	f.prs.mu.Lock()
	f.prs.hangReads = true
	f.prs.mu.Unlock()
	f.b.prReads.wait = 50 * time.Millisecond

	began := time.Now()
	items, err := f.b.Inbox(context.Background(), api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > time.Second {
		t.Fatalf("the inbox took %v with GitHub unreachable, want under a second", took)
	}
	i := slices.IndexFunc(items, func(it api.InboxItem) bool { return it.Ticket == "DEV-28" })
	if i < 0 || !strings.HasPrefix(items[i].Text, "approve https://github.com/o/r/pull/8") {
		t.Fatalf("inbox = %+v, want DEV-28 as approve <link> from the store", items)
	}

	// The epic page answers from the store too.
	began = time.Now()
	need := epicNeeds(t, f)
	if took := time.Since(began); took > time.Second {
		t.Fatalf("the epic's needs took %v with GitHub unreachable, want under a second", took)
	}
	if len(need.Approvals) != 1 || need.Approvals[0].Ticket != "DEV-28" {
		t.Fatalf("approvals = %+v, want DEV-28 from the store", need.Approvals)
	}
}

// A green pull request waiting only on approval shows as approve <link>,
// with no webhook set, even when its run is not the one the inbox reads.
func TestAGreenPullRequestWaitingOnApprovalAlwaysShows(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	items := dev28Items(t, f)
	if len(items) != 1 || !strings.HasPrefix(items[0].Text, "approve https://github.com/o/r/pull/8") {
		t.Fatalf("DEV-28's items = %+v, want approve <link>", items)
	}

	// A newer run of other tickets: the latest inbox still shows #8.
	ctx := context.Background()
	newer, err := f.st.CreateRun(ctx, store.Run{Epic: "Other", StartedBy: "n", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: newer.ID, Key: "DEV-50", State: scheduler.StateBuilding}); err != nil {
		t.Fatal(err)
	}
	latest, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(latest, func(it api.InboxItem) bool { return it.Ticket == "DEV-28" })
	if i < 0 || !strings.HasPrefix(latest[i].Text, "approve https://github.com/o/r/pull/8") || latest[i].RunID != f.run.ID {
		t.Fatalf("latest inbox = %+v, want DEV-28's approve <link> from run %d", latest, f.run.ID)
	}
}

// The epic page leads with the pull requests waiting on approval, each
// with how many tickets it unblocks, in merge-line order.
func TestTheEpicPageLeadsWithApprovalsAndWhatEachUnblocks(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.prReads.wait = 0
	if err := f.st.ApprovePlan(context.Background(), f.run.ID, "n"); err != nil {
		t.Fatal(err)
	}
	noteApproval(t, f.st, f.run.ID, "DEV-31", 10, "https://github.com/o/r/pull/10")
	noteApproval(t, f.st, f.run.ID, "DEV-28", 8, "https://github.com/o/r/pull/8")
	f.prs.mu.Lock()
	f.prs.hangReads = true
	f.prs.mu.Unlock()

	need := epicNeeds(t, f)
	got := need.Approvals
	if len(got) != 2 || got[0].Ticket != "DEV-28" || got[1].Ticket != "DEV-31" {
		t.Fatalf("approvals = %+v, want DEV-28 then DEV-31 (build order)", got)
	}
	// DEV-31 consumes what DEV-28 produces and is not done.
	if got[0].Unblocks != 1 || got[1].Unblocks != 0 || got[0].URL != "https://github.com/o/r/pull/8" || got[0].PR != 8 {
		t.Fatalf("approvals = %+v, want DEV-28 unblocking 1 and DEV-31 none", got)
	}
}

// A CI fix round waiting for a conflict set or a lease says so in the
// inbox and in status, naming who holds what.
func TestAWaitingCIFixRoundShowsItsReason(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.prReads.wait = 0
	ctx := context.Background()
	why := "CI fix waits: DEV-29 holds o/r:api"
	if err := f.st.SetTicketWaits(ctx, f.run.ID, "DEV-31", why); err != nil {
		t.Fatal(err)
	}
	items, err := f.b.Inbox(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(items, func(it api.InboxItem) bool { return it.Ticket == "DEV-31" && it.Text == why }) {
		t.Fatalf("inbox = %+v, want DEV-31 saying %q", items, why)
	}
	st, err := f.b.RunStatus(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.Text, why) {
		t.Fatalf("status lacks %q:\n%s", why, st.Text)
	}
}
