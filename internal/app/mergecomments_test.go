package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
)

// A file tracker dates no comment and keeps no history, and afm writes no
// comment on a merge, so what the ticket already said when the merge was
// recorded is what the tester did not say.
func TestABounceOfAnUndatedTrackerTakesTheCommentsMadeAfterTheMerge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	f.b.cfg.Pack.Statuses.QAFailed = "QA Failed"
	dir := t.TempDir()
	file := filepath.Join(dir, "DEV-40.md")
	setStatus := func(status string) {
		t.Helper()
		data := "---\ntitle: Export rows\nstatus: " + status + "\n---\nExport every row.\n"
		if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	setStatus("In Review")
	ft, err := filetracker.New(dir, filetracker.Config{Prefix: "DEV", Statuses: []string{"Todo", "In Review", "Done", "QA Failed"}})
	if err != nil {
		t.Fatal(err)
	}
	comment := func(body string) {
		t.Helper()
		if err := ft.Comment(ctx, "DEV-40", body); err != nil {
			t.Fatal(err)
		}
	}
	comment("Use the existing column order.")
	merges := &fakeMerges{found: map[string][]github.MergedPull{"head afm/dev-40": {
		{Number: 50, Head: "afm/dev-40", MergeCommit: "c50", MergedAt: time.Now().Add(time.Hour)},
	}}}
	f.b.cfg.Merges = func(string) (mergeFinder, error) { return merges, nil }
	f.b.cfg.Mover = func() (ticketMover, error) { return ft, nil }
	f.b.cfg.Bounces = func() (bounceTracker, error) { return ft, nil }
	runWith(t, f.st, store.RunFinished,
		store.Ticket{Key: "DEV-40", State: scheduler.StateHeld, Branch: "afm/dev-40", PR: 50})

	f.b.sweep(ctx) // records the merge and moves the ticket to Done
	comment("The export drops a row.")
	setStatus("QA Failed")
	f.b.sweep(ctx)

	rs, err := f.st.ListResumes(ctx, "DEV-40")
	if err != nil || len(rs) != 1 {
		t.Fatalf("resumes = %+v, %v; want one", rs, err)
	}
	if rs[0].Note != "The export drops a row." {
		t.Errorf("note = %q, want only the comment made after the merge", rs[0].Note)
	}
}

// A merge afm only learns of from GitHub keeps the ticket's comments too,
// as it records it. A ticket already done is past that: what it says now may
// be a tester's, so nothing is kept for it.
func TestAMergeMadeOutsideAfmKeepsTheTicketsComments(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		state string
		want  []store.SaidComment
	}{
		{state: scheduler.StateReview, want: []store.SaidComment{{Author: "naresh", Body: "Agreed."}}},
		{state: scheduler.StateDone},
	} {
		t.Run(tt.state, func(t *testing.T) {
			t.Parallel()
			h := writerFixture(t, tt.state)
			h.b.cfg.Mover = func() (ticketMover, error) {
				return &fakeBounces{fakeMover: fakeMover{status: map[string]string{}},
					said: map[string][]tracker.Comment{"DEV-31": {{Author: "naresh", Body: "Agreed."}}}}, nil
			}
			mergeOutside(h)

			if err := h.b.noticePRMerges(context.Background()); err != nil {
				t.Fatal(err)
			}

			said, err := h.st.MergeComments(context.Background(), "DEV-31", 10)
			if (tt.want == nil) != errors.Is(err, store.ErrNotFound) || !slices.Equal(said, tt.want) {
				t.Errorf("kept comments = %+v, %v; want %+v", said, err, tt.want)
			}
		})
	}
}
