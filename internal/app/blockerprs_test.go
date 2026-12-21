package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/store/storetest"
)

// runOfTicket saves t in a new run of repo and returns the run.
func runOfTicket(t *testing.T, st *store.Store, repo string, tk store.Ticket) int64 {
	t.Helper()
	ctx := context.Background()
	r, err := st.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "n", State: store.RunPlanned, Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	tk.RunID = r.ID
	if err := st.SaveTicket(ctx, tk); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

// A ticket in one repo waits on a blocker built and merged in another. The
// blocker's merged state is read from its pull request on GitHub, in that
// repo, not from a local clone.
func TestABlockerInAnotherRepoIsReadFromItsPullRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	runOfTicket(t, st, "acme/orbit", store.Ticket{Key: "XY-4745", State: "merged", PR: 12})
	consumer := runOfTicket(t, st, "acme/web", store.Ticket{Key: "XY-4743", State: "building"})
	runOfTicket(t, st, "acme/web", store.Ticket{Key: "XY-4700", State: "merged", PR: 7})
	runOfTicket(t, st, "acme/orbit", store.Ticket{Key: "XY-4746", State: "building"})
	var asked []string
	exec := func(_ context.Context, _ string, args []string) (string, string, error) {
		asked = append(asked, strings.Join(args, " "))
		if slices.Contains(args, "acme/orbit") && slices.Contains(args, "12") {
			return `{"state":"MERGED","mergeCommit":{"oid":"528faeeb"},"url":"https://github.com/acme/orbit/pull/12"}`, "", nil
		}
		return "", "unexpected", errors.New("unexpected gh call")
	}
	b := blockerPRs{st: st, runID: consumer, gh: github.NewPool(github.Config{Exec: exec})}

	got, err := b.BlockerPR(ctx, "XY-4743", "XY-4745")
	if err != nil {
		t.Fatalf("BlockerPR: %v", err)
	}
	want := scheduler.BlockerPR{Key: "XY-4745", Repo: "acme/orbit", PR: 12, State: "MERGED", MergeCommit: "528faeeb", URL: "https://github.com/acme/orbit/pull/12"}
	if got != want {
		t.Errorf("BlockerPR = %+v, want %+v", got, want)
	}
	for _, other := range []string{"XY-4700", "XY-4746", "XY-9999"} { // same repo, no pull request, never built
		if _, err := b.BlockerPR(ctx, "XY-4743", other); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("BlockerPR(%s) err = %v, want not found", other, err)
		}
	}
	if len(asked) != 1 {
		t.Errorf("gh calls = %q, want only XY-4745's pull request read", asked)
	}
}
