package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Unpushed on the fake: the commits each ticket's worktree has that its
// remote branch lacks, and the branch each was asked about.
func (f *fakeSandboxes) Unpushed(_ context.Context, key, branch string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.askedUnpushed = append(f.askedUnpushed, key+" "+branch)
	return f.unpushed[key], nil
}

// earlierRun records, in a run before r's, DEV-1's open pull request 12 on
// afm/dev-1, with a must-fix review finding, a red CI check and a person's
// note, as a run afm stopped leaves them.
func earlierRun(t *testing.T, r *rig) {
	t.Helper()
	ctx := context.Background()
	run, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: run.ID, Key: "DEV-1", State: StateReview, Branch: "afm/dev-1", PR: 12, Attempts: 1}); err != nil {
		t.Fatal(err)
	}
	add := func(kind string, v any) {
		body, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.store.AppendEvent(ctx, store.Event{RunID: run.ID, Kind: kind, Subject: "DEV-1", Body: string(body)}); err != nil {
			t.Fatal(err)
		}
	}
	add(review.EventReviewFindings, review.Recorded{Findings: []review.Finding{{Severity: review.MustFix, File: "a.go", Line: 3, Summary: "nil map write"}}})
	add(EventCIFailed, ciBody{PR: 12, Checks: []string{"make lint"}})
	add(EventResumed, resumeBody{By: "naresh", Note: "keep the old flag working"})
}

// A ticket an earlier run left with its branch pushed and its pull
// request open builds on the worker afm chose, not on the conductor. The
// worker gets the branch and pull request, and its new builder's brief
// tells of the earlier work: the pull request, its open review and CI
// findings and the person's latest note. The conductor's worktree is not
// retired as the ticket moves.
func TestAContinuedTicketWithItsWorkPushedBuildsOnAWorker(t *testing.T) {
	t.Parallel()
	r, fw := workerRig(t, 1, map[string]int{"ann-mbp": 1})
	r.placement = workerPlacement{}
	w := &orderedWorkers{fakeWorkers: fw, orders: map[string]WorkOrder{}}
	r.workers = w
	earlierRun(t, r)
	done := runAsync(context.Background(), r.scheduler(t, 1))
	if key := workerStarted(t, fw); key != "DEV-1" {
		t.Fatalf("worker started %s; want DEV-1", key)
	}
	fw.mu.Lock()
	o := w.orders["DEV-1"]
	fw.mu.Unlock()
	close(fw.release)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	e := o.Earlier
	if e == nil || e.Branch != "afm/dev-1" || e.PR != 12 {
		t.Fatalf("earlier work = %+v; want branch afm/dev-1 and pull request 12", e)
	}
	b := o.Brief("DEV-1", e.Branch, "")
	for _, want := range []string{"pull request 12", "afm/dev-1", "a.go:3", "nil map write", "make lint", "keep the old flag working", "naresh"} {
		if !strings.Contains(b, want) {
			t.Errorf("brief lacks %q:\n%s", want, b)
		}
	}
	for _, c := range r.sandboxes.calls() {
		if strings.HasSuffix(c, "DEV-1") && !strings.HasPrefix(c, "merged") {
			t.Errorf("the conductor's worktree was retired as the ticket moved: %s", c)
		}
	}
}

// A ticket whose worktree on the conductor has commits its remote
// branch lacks stays on the conductor, and its place says why.
func TestATicketWithUnpushedCommitsStaysOnTheConductor(t *testing.T) {
	t.Parallel()
	r, fw := workerRig(t, 1, map[string]int{"ann-mbp": 1})
	r.placement = workerPlacement{}
	r.workers = &orderedWorkers{fakeWorkers: fw, orders: map[string]WorkOrder{}}
	r.sandboxes.unpushed = map[string][]string{"DEV-1": {"half the widgets"}}
	s := r.scheduler(t, 1)
	l := newLoop()
	l.continuing["DEV-1"] = &carried{run: r.runID, branch: "afm/dev-1", pr: 12}
	room := Room{ConductorFree: 1, WorkerFree: map[string]int{"ann-mbp": 1}}

	p, worker := s.choose(context.Background(), l, tracker.Ticket{Key: "DEV-1"}, room)
	if worker != "" || p.Machine != Conductor {
		t.Fatalf("placed %+v on %q; want the conductor", p, worker)
	}
	if !strings.Contains(p.Why, "not pushed") || !strings.Contains(p.Why, "half the widgets") || !strings.Contains(p.Why, "ann-mbp") {
		t.Errorf("why = %q; want the unpushed commit named", p.Why)
	}

	// Pushed, the same ticket goes to the worker.
	r.sandboxes.unpushed = nil
	if p, worker := s.choose(context.Background(), l, tracker.Ticket{Key: "DEV-1"}, room); worker != "ann-mbp" {
		t.Errorf("placed %+v on %q once pushed; want ann-mbp", p, worker)
	}
	if got := r.sandboxes.askedUnpushed; len(got) == 0 || got[0] != "DEV-1 afm/dev-1" {
		t.Errorf("Unpushed asked %v; want DEV-1 on its branch", got)
	}
}

// A round handed to a ticket's pinned worker carries what the
// round asks, so the worker does that round rather than a fresh build.
func TestAnEarlierBriefCarriesTheRoundItAsksFor(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, round string
		want        bool
	}{
		{"a round", "Merge the base and resolve the conflicts in a.go.", true},
		{"no round", "  ", false},
	} {
		b := earlierBrief(&Earlier{Branch: "afm/dev-1", PR: 12, Round: tc.round})
		if got := strings.Contains(b, "## This round"); got != tc.want {
			t.Errorf("%s: brief has the round section = %v, want %v:\n%s", tc.name, got, tc.want, b)
		}
		if tc.want && !strings.Contains(b, tc.round) {
			t.Errorf("%s: brief lacks the round's text:\n%s", tc.name, b)
		}
	}
}

// A ticket a person resumed with a note into a new run, pinned to
// a worker, has the note given with its latest resume in its grant's brief,
// as the conductor's own builder would be told it, with or without an open
// pull request to build on. The resume is taken, so no later build is told
// it again.
func TestAResumedTicketOnAWorkerIsToldThePersonsLatestNote(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		pr   int
	}{
		{"with its pull request open", 12},
		{"with no pull request", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, fw := workerRig(t, 1, map[string]int{"ann-mbp": 1})
			r.placement = workerPlacement{}
			w := &orderedWorkers{fakeWorkers: fw, orders: map[string]WorkOrder{}}
			r.workers = w
			resumedTwice(t, r, tc.pr)
			pin(t, r, "DEV-1", "ann-mbp")

			o := orderOnWorker(t, r, w)
			b := o.Brief("DEV-1", "afm/dev-1", "")
			if !strings.Contains(b, "The latest note from a person") || !strings.Contains(b, "change two lines of TESTS.md") || !strings.Contains(b, "naresh") {
				t.Errorf("brief lacks the person's latest note:\n%s", b)
			}
			if strings.Contains(b, "rename the old flag") {
				t.Errorf("brief carries an older resume's note:\n%s", b)
			}
			resumesTakenBy(t, r, r.runID)
		})
	}
}

// resumedTwice records DEV-1 moved out of a run before r's by a person's
// resume, with pull request pr open on afm/dev-1 when pr is not 0, and two
// resumes of it with notes, the newer "change two lines of TESTS.md".
func resumedTwice(t *testing.T, r *rig, pr int) {
	t.Helper()
	ctx := context.Background()
	held, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	branch := ""
	if pr != 0 {
		branch = "afm/dev-1"
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: held.ID, Key: "DEV-1", State: StateMoved, Branch: branch, PR: pr, Attempts: 1}); err != nil {
		t.Fatal(err)
	}
	for _, note := range []string{"rename the old flag", "change two lines of TESTS.md"} {
		if _, err := r.store.RequestResume(ctx, store.Resume{RunID: held.ID, TicketKey: "DEV-1", By: "naresh", Note: note}); err != nil {
			t.Fatal(err)
		}
	}
}

// orderOnWorker runs r's scheduler until DEV-1 builds on a worker, and is
// the work order the worker was handed.
func orderOnWorker(t *testing.T, r *rig, w *orderedWorkers) WorkOrder {
	t.Helper()
	done := runAsync(context.Background(), r.scheduler(t, 1))
	if key := workerStarted(t, w.fakeWorkers); key != "DEV-1" {
		t.Fatalf("worker started %s; want DEV-1", key)
	}
	w.mu.Lock()
	o := w.orders["DEV-1"]
	w.mu.Unlock()
	close(w.release)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return o
}

// resumesTakenBy fails unless every resume of DEV-1 was taken by run.
func resumesTakenBy(t *testing.T, r *rig, run int64) {
	t.Helper()
	rs, err := r.store.ListResumes(context.Background(), "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range rs {
		if x.TakenBy != run {
			t.Errorf("resume %q taken by run %d; want %d", x.Note, x.TakenBy, run)
		}
	}
}
