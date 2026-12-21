package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// inReview records DEV-31 in review with pull request 10 on afm/dev-31, and
// the builder session it had.
func inReview(t *testing.T, f *backendFixture) {
	t.Helper()
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-31", State: scheduler.StateReview, Branch: "afm/dev-31", PR: 10}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveSession(ctx, store.Session{ID: "sess-31", RunID: f.run.ID, TicketKey: "DEV-31", Role: "builder"}); err != nil {
		t.Fatal(err)
	}
}

// A ticket could show review with a draft pull request that would never
// move, and afm resume refused it as not held or stalled. A ticket in
// review whose pull request is a draft afm has not moved for over an hour
// is resumed, and the resume says what afm does with it.
func TestResumeTakesATicketInReviewWhoseDraftAfmLeftUnmoved(t *testing.T) {
	t.Parallel()
	f, q := resumeFixture(t)
	inReview(t, f)
	f.prs.pulls[10] = github.Pull{Number: 10, State: github.Open, Draft: true}
	f.b.cfg.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	ctx := context.Background()

	got, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{By: "ana", Note: "bring it up to date"})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	for _, want := range []string{"draft pull request 10", "afm/dev-31", "has not moved"} {
		if !strings.Contains(got.Next, want) {
			t.Errorf("Next = %q, want it to say %q", got.Next, want)
		}
	}
	if got.Session != "sess-31" {
		t.Errorf("Session = %q, want the builder's own sess-31", got.Session)
	}
	if len(q.moves) != 1 || q.moves[0] != "DEV-31 Todo" {
		t.Errorf("tracker moves = %v, want DEV-31 to Todo", q.moves)
	}
	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-31"); tk.State != scheduler.StateResumed || tk.PR != 10 || tk.Branch != "afm/dev-31" {
		t.Errorf("DEV-31 = %+v, want resumed with its branch and pull request kept", tk)
	}
}

// A ticket in review that is not a stuck draft is still refused, as any
// ticket neither held nor stalled is.
func TestResumeStillRefusesATicketInReviewThatIsNotAStuckDraft(t *testing.T) {
	t.Parallel()
	later := func() time.Time { return time.Now().Add(2 * time.Hour) }
	for _, tc := range []struct {
		name string
		pull github.Pull
		now  func() time.Time
	}{
		{"a draft afm moved within the hour", github.Pull{Number: 10, State: github.Open, Draft: true}, nil},
		{"ready for review", github.Pull{Number: 10, State: github.Open}, later},
		{"merged", github.Pull{Number: 10, State: github.Merged, Draft: true}, later},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, q := resumeFixture(t)
			inReview(t, f)
			f.prs.pulls[10] = tc.pull
			f.b.cfg.Now = tc.now
			_, err := f.b.Resume(context.Background(), api.Latest, "DEV-31", api.ResumeOptions{By: "ana"})
			if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "not held or stalled") {
				t.Errorf("Resume = %v, want a conflict saying it is not held or stalled", err)
			}
			if len(q.moves) != 0 {
				t.Errorf("tracker moves = %v, want none", q.moves)
			}
		})
	}
}
