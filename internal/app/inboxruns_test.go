package app

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// sharedKinds are the kinds both Home's needs-me and the inbox list, by
// the inbox's name: Home calls a decision a question.
var sharedKinds = []string{"merge", "review", "held", "decision"}

// homeNeeds is every needs-me item of every card on Home, one key each.
func homeNeeds(h api.Home) []string {
	var out []string
	for _, e := range h.Epics {
		for _, it := range e.NeedsMe.Items {
			kind := it.Kind
			if kind == api.NeedQuestion {
				kind = "decision"
			}
			if slices.Contains(sharedKinds, kind) {
				out = append(out, needKey(kind, it.Run, it.Ticket, it.Decision))
			}
		}
	}
	slices.Sort(out)
	return out
}

// inboxNeeds is every inbox item of the kinds Home lists too, one key each.
func inboxNeeds(items []api.InboxItem) []string {
	var out []string
	for _, it := range items {
		if slices.Contains(sharedKinds, it.Kind) {
			out = append(out, needKey(it.Kind, it.RunID, it.Ticket, it.Decision))
		}
	}
	slices.Sort(out)
	return out
}

func needKey(kind string, run int64, ticket string, decision int64) string {
	if kind == "decision" {
		return fmt.Sprintf("decision %d", decision)
	}
	return fmt.Sprintf("%s run %d %s", kind, run, ticket)
}

// afm inbox without --run lists every running run's items, the same set
// Home's needs-me lists, so a ready pull request or a hold in an older
// running run is not missed when only the newest run is read.
func TestInboxWithoutARunListsEveryRunningRunAsHomeDoes(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	ctx := context.Background()
	second, err := f.st.CreateRun(ctx, store.Run{Epic: "Second", StartedBy: "n", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	third, err := f.st.CreateRun(ctx, store.Run{Epic: "Third", StartedBy: "n", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	f.prs.pulls[20] = github.Pull{Number: 20, State: github.Open, HeadSHA: "h20", URL: "u20", Title: "Reports (DEV-50)", MergeState: "clean"}
	for _, tk := range []store.Ticket{
		{RunID: second.ID, Key: "DEV-40", State: scheduler.StateHeld, Waits: "needs a schema call"},
		{RunID: third.ID, Key: "DEV-50", State: scheduler.StateReview, Branch: "afm/dev-50", PR: 20},
	} {
		if err := f.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	q, err := f.st.FilePersonDecision(ctx, store.PersonDecision{RunID: third.ID, Asker: "architect", Question: "Which report format?",
		Tickets: []string{"DEV-51"}, Options: []string{"CSV", "PDF"}, Recommended: 1, Reason: "simpler"})
	if err != nil {
		t.Fatal(err)
	}

	h, err := f.b.Home(ctx)
	if err != nil {
		t.Fatal(err)
	}
	items, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		fmt.Sprintf("decision %d", q.ID),
		needKey("held", second.ID, "DEV-40", 0),
		needKey("merge", f.run.ID, "DEV-28", 0),
		needKey("merge", third.ID, "DEV-50", 0),
	}
	slices.Sort(want)
	if got := homeNeeds(h); !slices.Equal(got, want) {
		t.Fatalf("Home's needs-me = %q, want %q", got, want)
	}
	if got := inboxNeeds(items); !slices.Equal(got, want) {
		t.Errorf("afm inbox = %q, want Home's needs-me %q", got, want)
	}
}
