package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/linear/lineartest"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fakeBounces is a tracker that also reads comments.
type fakeBounces struct {
	fakeMover
	said map[string][]tracker.Comment
}

func (f *fakeBounces) Comments(_ context.Context, key string) ([]tracker.Comment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.said[key]), nil
}

// bounceFixture is a backend whose pack names a QA failed status, with
// DEV-40 done in a finished run, its builder's session recorded.
func bounceFixture(t *testing.T, said []tracker.Comment) (*backendFixture, store.Run, *fakeBounces) {
	t.Helper()
	f := newBackendFixture(t)
	f.b.cfg.Pack.Statuses.QAFailed = "QA Failed"
	done := runWith(t, f.st, store.RunFinished,
		store.Ticket{Key: "DEV-40", State: scheduler.StateDone, Branch: "afm/dev-40", PR: 50})
	if err := f.st.SaveSession(context.Background(), store.Session{ID: "sess-40", RunID: done.ID, TicketKey: "DEV-40",
		Role: "builder", Runtime: "claude"}); err != nil {
		t.Fatal(err)
	}
	tr := &fakeBounces{fakeMover: fakeMover{status: map[string]string{"DEV-40": "QA Failed", "DEV-30": "Done"}},
		said: map[string][]tracker.Comment{"DEV-40": said}}
	f.b.cfg.Bounces = func() (bounceTracker, error) { return tr, nil }
	return f, done, tr
}

// A tester moves DEV-40 to QA Failed with two comments after afm's merge
// comment. The sweep puts it back in the ready status, says nothing on the
// ticket, keeps the comments for the next run's builder and shows the
// bounce on the ticket's timeline. A second sweep does nothing more.
func TestSweepSendsATicketQAFailedBackToItsBuilder(t *testing.T) {
	t.Parallel()
	f, done, tr := bounceFixture(t, []tracker.Comment{
		{Author: "naresh", Body: "Looks good"},
		{Author: "afm", Body: "Merged: https://github.com/o/r/pull/50 as abc123"},
		{Author: "Tess", Body: "The login button does nothing on Safari."},
		{Author: "Tess", Body: "Also the error text is cut off."},
	})
	ctx := context.Background()

	f.b.sweep(ctx)

	if want := []string{"DEV-40 to Todo"}; !slices.Equal(tr.moves, want) {
		t.Errorf("tracker moves = %q, want %q", tr.moves, want)
	}
	if len(tr.comments) != 0 {
		t.Errorf("tracker comments = %q, want none", tr.comments)
	}
	checkTessResume(t, f.st, done.ID)
	checkBounceStep(t, f.b, done.ID)

	f.b.sweep(ctx)
	if rs, _ := f.st.ListResumes(ctx, "DEV-40"); len(rs) != 1 || len(tr.moves) != 1 {
		t.Errorf("second sweep: resumes %+v, moves %q; want nothing new", rs, tr.moves)
	}
}

// checkTessResume checks DEV-40's one resume is Tess's first bounce of
// pull request 50, into its builder's session, with only the comments made
// since the merge.
func checkTessResume(t *testing.T, st *store.Store, runID int64) {
	t.Helper()
	rs, err := st.ListResumes(context.Background(), "DEV-40")
	if err != nil || len(rs) != 1 {
		t.Fatalf("resumes = %+v, %v; want one", rs, err)
	}
	r := rs[0]
	if r.RunID != runID || r.Round != 1 || r.PR != 50 || r.Session != "sess-40" || r.By != "Tess" {
		t.Errorf("resume = %+v, want round 1 of pull request 50 from Tess, into sess-40", r)
	}
	for _, want := range []string{"login button does nothing", "error text is cut off"} {
		if !strings.Contains(r.Note, want) {
			t.Errorf("note lacks %q:\n%s", want, r.Note)
		}
	}
	if strings.Contains(r.Note, "Looks good") {
		t.Errorf("note has a comment from before the merge:\n%s", r.Note)
	}
}

// checkBounceStep checks DEV-40's timeline shows Tess sending it back, with
// her comments.
func checkBounceStep(t *testing.T, b *backend, runID int64) {
	t.Helper()
	steps, err := b.TicketTimeline(context.Background(), api.RunRef(runID), "DEV-40")
	if err != nil {
		t.Fatal(err)
	}
	if !hasStep(steps, "Sent back by QA", "login button does nothing") {
		t.Errorf("timeline = %+v, want the bounce with the tester's comments", steps)
	}
	for _, s := range steps {
		if s.Title == "Sent back by QA" && (s.Actor.Kind != api.ActorPerson || s.Actor.Name != "Tess") {
			t.Errorf("bounce actor = %+v, want Tess", s.Actor)
		}
	}
}

// A tester who sends a ticket back with no comment still bounces it; the
// builder is told there were none.
func TestSweepBouncesATicketWithNoComments(t *testing.T) {
	t.Parallel()
	f, done, tr := bounceFixture(t, []tracker.Comment{{Author: "afm", Body: "Merged: https://github.com/o/r/pull/50 as abc123"}})
	ctx := context.Background()

	f.b.sweep(ctx)

	rs, err := f.st.ListResumes(ctx, "DEV-40")
	if err != nil || len(rs) != 1 {
		t.Fatalf("resumes = %+v, %v; want one", rs, err)
	}
	if rs[0].Note != "" || rs[0].By == "" || rs[0].Round != 1 {
		t.Errorf("resume = %+v, want round 1 with no note", rs[0])
	}
	if len(tr.moves) != 1 {
		t.Errorf("tracker moves = %q, want the move back to ready", tr.moves)
	}
	steps, err := f.b.TicketTimeline(ctx, api.RunRef(done.ID), "DEV-40")
	if err != nil {
		t.Fatal(err)
	}
	if !hasStep(steps, "Sent back by QA", "no comments") {
		t.Errorf("timeline = %+v, want the bounce saying there were no comments", steps)
	}
}

// afm writes no comment when a pull request merges, so the tester's
// comments are those made after GitHub says the ticket's own pull request
// merged.
func TestABounceTakesTheCommentsMadeAfterTheMerge(t *testing.T) {
	t.Parallel()
	merged := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	f, _, _ := bounceFixture(t, []tracker.Comment{
		{Author: "naresh", Body: "Looks good", At: merged.Add(-time.Hour)},
		{Author: "Tess", Body: "The login button does nothing on Safari.", At: merged.Add(time.Minute)},
	})
	gh := &fakeMerges{found: map[string][]github.MergedPull{"head afm/dev-40": {
		{Number: 50, MergedAt: merged}, {Number: 12, MergedAt: merged.Add(-48 * time.Hour)},
	}}}
	f.b.cfg.Merges = func(string) (mergeFinder, error) { return gh, nil }
	ctx := context.Background()

	f.b.sweep(ctx)

	rs, err := f.st.ListResumes(ctx, "DEV-40")
	if err != nil || len(rs) != 1 {
		t.Fatalf("resumes = %+v, %v; want one", rs, err)
	}
	if rs[0].Note != "Tess: The login button does nothing on Safari." {
		t.Errorf("note = %q, want only the comment made after the merge", rs[0].Note)
	}
}

// historyBounces is a tracker that keeps history and dates no comment.
type historyBounces struct {
	*fakeBounces
	history []tracker.Activity
}

func (h historyBounces) History(context.Context, string) ([]tracker.Activity, error) {
	return h.history, nil
}

// With undated comments, the tracker's history says which came after the
// ticket was moved to done; with no history either, every comment is given,
// saying some may be from before the merge.
func TestABounceOfUndatedCommentsSaysWhatItCanTell(t *testing.T) {
	t.Parallel()
	said := []tracker.Comment{{Body: "Looks good"}, {Body: "The export drops a row."}}
	tests := []struct {
		name    string
		history []tracker.Activity
		want    string
	}{
		{name: "history", history: []tracker.Activity{{Comment: said[0]}, {Moved: "Done"}, {Comment: said[1]}, {Moved: "QA Failed"}},
			want: "The export drops a row."},
		{name: "merged before afm kept them", want: untimed + "\n\nLooks good\n\nThe export drops a row."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, _, tr := bounceFixture(t, said)
			if tt.history != nil {
				f.b.cfg.Bounces = func() (bounceTracker, error) { return historyBounces{tr, tt.history}, nil }
			}
			ctx := context.Background()

			f.b.sweep(ctx)

			rs, err := f.st.ListResumes(ctx, "DEV-40")
			if err != nil || len(rs) != 1 || rs[0].Note != tt.want {
				t.Errorf("resumes = %+v, %v; want the note %q", rs, err, tt.want)
			}
		})
	}
}

// A done ticket still in the done status, or whose newest run is a later
// one, is not bounced; nor is anything when the pack names no QA failed
// status.
func TestSweepLeavesOtherDoneTicketsAlone(t *testing.T) {
	t.Parallel()
	f, _, tr := bounceFixture(t, nil)
	ctx := context.Background()
	runWith(t, f.st, store.RunRunning, store.Ticket{Key: "DEV-40", State: scheduler.StateBuilding})
	f.b.sweep(ctx)
	if len(tr.moves) != 0 {
		t.Errorf("tracker moves = %q, want none while a later run builds DEV-40", tr.moves)
	}

	f, _, tr = bounceFixture(t, nil)
	f.b.cfg.Pack.Statuses.QAFailed = ""
	f.b.sweep(ctx)
	if len(tr.moves) != 0 {
		t.Errorf("tracker moves = %q, want none with no QA failed status", tr.moves)
	}
}

// A sweep over a large run's done tickets reads their statuses in one
// batched read, not one call each, and still bounces the one QA
// sent back; the tickets waiting on a bounce are read in one more.
func TestASweepReadsDoneTicketsInOneBatchedRead(t *testing.T) {
	t.Parallel()
	f, _, tr := bounceFixture(t, nil)
	ctx := context.Background()
	var many []store.Ticket
	for n := 1000; n < 1149; n++ {
		key := fmt.Sprintf("DEV-%d", n)
		many = append(many, store.Ticket{Key: key, State: scheduler.StateDone, Branch: "afm/" + key, PR: n})
		tr.status[key] = "Done"
	}
	runWith(t, f.st, store.RunFinished, many...)

	f.b.sweep(ctx)
	if !slices.Contains(tr.moves, "DEV-40 to Todo") {
		t.Errorf("tracker moves = %q, want DEV-40 sent back to Todo", tr.moves)
	}
	gets, lists := tr.calls()
	if gets != 0 {
		t.Errorf("the sweep read %d tickets one by one, want none", gets)
	}
	// One for the 150 done tickets, one for DEV-40 once it waits on its
	// bounce.
	if lists != 2 {
		t.Errorf("the sweep made %d batched reads, want 2", lists)
	}
	f.b.sweep(ctx)
	if gets, lists = tr.calls(); gets != 0 || lists != 4 {
		t.Errorf("after the second sweep: %d single and %d batched reads, want 0 and 4", gets, lists)
	}
}

// The Linear calls an hour of sweeps makes, measured with a real Linear
// client, for a run of 150 tickets with 140 done and 10 open. Each done
// ticket was a call a sweep in an older afm (about 140 a sweep, 1,680 an
// hour); now they are read in pages of 50.
func TestAnHourOfSweepsOfALargeRunStaysWellUnderLinearsAllowance(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.cfg.Pack.Statuses.QAFailed = "QA Failed"
	status := map[string]string{}
	var tickets []store.Ticket
	for n := 1; n <= 150; n++ {
		key := fmt.Sprintf("DEV-%d", n)
		state, tracked := scheduler.StateDone, "Done"
		if n > 140 {
			state, tracked = scheduler.StateBuilding, "In Progress"
		}
		status[key] = tracked
		tickets = append(tickets, store.Ticket{Key: key, State: state, Branch: "afm/" + key, PR: n})
	}
	runWith(t, f.st, store.RunRunning, tickets...)
	srv, client := lineartest.New(t, status)
	f.b.cfg.Bounces = func() (bounceTracker, error) { return client, nil }

	for range 12 {
		f.b.sweep(context.Background())
	}
	t.Logf("an hour of sweeps of a 150-ticket run with 10 open: %d Linear calls %v", srv.Calls(), srv.Ops())
	// Three pages of 50 for the 140 done tickets, twelve times.
	if got := srv.Calls(); got > 36 {
		t.Errorf("an hour of sweeps made %d Linear calls, want no more than 36", got)
	}
}

// A done ticket built in a run's second repo is sent back like one in the
// run's own repo.
func TestSweepBouncesATicketInARunsOtherRepo(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.cfg.Pack.Statuses.QAFailed = "QA Failed"
	done := runWith(t, f.st, store.RunFinished,
		store.Ticket{Key: "DEV-41", Repo: "o/web", State: scheduler.StateDone, Branch: "afm/dev-41", PR: 7})
	tr := &fakeBounces{fakeMover: fakeMover{status: map[string]string{"DEV-41": "QA Failed"}},
		said: map[string][]tracker.Comment{"DEV-41": {{Author: "afm", Body: "Merged: https://github.com/o/web/pull/7 as w7"},
			{Author: "Tess", Body: "The web form does not submit."}}}}
	f.b.cfg.Bounces = func() (bounceTracker, error) { return tr, nil }

	f.b.sweep(context.Background())

	rs, err := f.st.ListResumes(context.Background(), "DEV-41")
	if err != nil || len(rs) != 1 {
		t.Fatalf("resumes = %+v, %v; want one", rs, err)
	}
	if rs[0].RunID != done.ID || rs[0].PR != 7 || !strings.Contains(rs[0].Note, "does not submit") {
		t.Errorf("resume = %+v, want pull request 7 of run %d with Tess's comment", rs[0], done.ID)
	}
}

// The run that takes a bounce says so, with the tester's comments.
func TestResumedStepOfABounce(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		b       eventBody
		title   string
		details []string
	}{
		{"same session", eventBody{By: "Tess", Session: "s", Note: "Tess: still broken", Round: 1, PR: 50},
			"Builder resumed for QA round 1", []string{"#50", "still broken"}},
		{"new builder, no comments", eventBody{By: "QA", Round: 2, PR: 51},
			"A new builder starts for QA round 2", []string{"#51", "no comments"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := resumedStep(tt.b)
			if s.Title != tt.title {
				t.Errorf("title = %q, want %q", s.Title, tt.title)
			}
			for _, d := range tt.details {
				if !strings.Contains(s.Detail, d) {
					t.Errorf("detail %q lacks %q", s.Detail, d)
				}
			}
		})
	}
}

func hasStep(steps []api.TimelineStep, title, detail string) bool {
	return slices.ContainsFunc(steps, func(s api.TimelineStep) bool {
		return s.Title == title && strings.Contains(s.Detail, detail)
	})
}

// Home's "QA sent back" notice for DEV-40 stays while the tracker has it in
// QA Failed, in afm's ready status, In Progress or In Review, and goes once
// a sweep reads it in Ready for QA or later; it comes back if QA fails it
// again. afm never moves the ticket to clear it.
func TestHomesQANoticeClearsOnceTheTicketIsBackInReadyForQA(t *testing.T) {
	t.Parallel()
	f, _, tr := bounceFixture(t, []tracker.Comment{{Author: "afm", Body: "Merged: https://github.com/o/r/pull/50 as abc123"}})
	f.b.cfg.Pack.Statuses.Done = "Ready for QA"
	ctx := context.Background()
	f.b.sweep(ctx)
	moves := len(tr.moves)
	for _, s := range []struct {
		status string
		shown  bool
	}{
		{"Todo", true},
		{"QA Failed", true},
		{"In Progress", true},
		{"In Review", true},
		{"Ready for QA", false},
		{"In QA", false},
		{"QA Failed", true},
		{"Done", false},
	} {
		tr.mu.Lock()
		tr.status["DEV-40"] = s.status
		tr.mu.Unlock()
		f.b.sweep(ctx)
		h, err := f.b.Home(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(needKinds(homeCard(t, h, "UI").NeedsMe), "qa:DEV-40"); got != s.shown {
			t.Errorf("in %s: QA notice shown = %v, want %v", s.status, got, s.shown)
		}
	}
	if len(tr.moves) != moves {
		t.Errorf("tracker moves = %q; want none after the bounce", tr.moves[moves:])
	}
}
