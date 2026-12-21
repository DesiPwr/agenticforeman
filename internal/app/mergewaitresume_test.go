package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

const waitRef = "refs/afm/recovery/dev-40/3"

// heldForMerge records DEV-40 as an answered decision leaves it: held,
// its work in a recovery ref, waiting for DEV-41 to merge by the answer
// to the decision that held it. DEV-41 is in review with pull request 12
// in the same run. It returns the decision.
func heldForMerge(t *testing.T, f *backendFixture) store.PersonDecision {
	t.Helper()
	ctx := context.Background()
	d, err := decision.File(ctx, f.st, store.PersonDecision{RunID: f.run.ID, Asker: "architect", Question: "How does DEV-40 get past the leak?",
		Tickets: []string{"DEV-40"}, Hold: []string{"DEV-40"}, Recommended: 1, Reason: "the leak is DEV-41's",
		Options: []string{"Skip the check", "resume DEV-40 only after DEV-41's leak fix merges, then merge main and re-run the check"}})
	if err != nil {
		t.Fatal(err)
	}
	if d, err = decision.Answer(ctx, f.st, d.ID, "2", "the fix is small", "naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	for _, tk := range []store.Ticket{
		{RunID: f.run.ID, Key: "DEV-40", State: scheduler.StateHeld, Branch: "afm/dev-40", Waits: scheduler.DecisionMergeWaits("DEV-41", d.ID)},
		{RunID: f.run.ID, Key: "DEV-41", State: scheduler.StateReview, Branch: "afm/dev-41", PR: 12},
	} {
		if err := f.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	body := fmt.Sprintf(`{"reason":"waiting on decision %d","ref":%q,"kept":"worktree /wt/dev-40"}`, d.ID, waitRef)
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventStallHeld, Subject: "DEV-40", Body: body}); err != nil {
		t.Fatal(err)
	}
	return d
}

// waitSweep gives the fixture's sweep a fake GitHub answering with merged
// and pull request states, and a tracker, and returns the resume's queue.
func waitSweep(f *backendFixture, merges *fakeMerges) *fakeQueue {
	q := &fakeQueue{}
	f.b.cfg.Queue = func() (ticketQueue, error) { return q, nil }
	f.b.cfg.Merges = func(string) (mergeFinder, error) { return merges, nil }
	f.b.cfg.Mover = func() (ticketMover, error) { return &fakeMover{status: map[string]string{}}, nil }
	return q
}

// While DEV-41 is open, DEV-40 stays held and Home says what it waits for.
// Once DEV-41's pull request merges on GitHub, the sweep resumes DEV-40
// with no person step: back in the queue, from its recovery ref, with the
// decision's note.
func TestAHeldTicketResumesWhenTheTicketItWaitsForMerges(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	d := heldForMerge(t, f)
	merges := &fakeMerges{found: map[string][]github.MergedPull{}}
	q := waitSweep(f, merges)
	ctx := context.Background()

	f.b.sweep(ctx)
	want := fmt.Sprintf("waits for DEV-41 to merge (decision %d)", d.ID)
	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-40"); tk.State != scheduler.StateHeld || tk.Waits != want {
		t.Fatalf("DEV-40 = %q waiting %q before DEV-41 merged, want held waiting %q", tk.State, tk.Waits, want)
	}
	if n := epicNeeds(t, f); !slices.ContainsFunc(n.Items, func(it api.NeedItem) bool { return it.Ticket == "DEV-40" && it.Text == want }) {
		t.Errorf("Home needs = %+v, want DEV-40 saying %q", n.Items, want)
	}

	merges.mu.Lock()
	merges.found["search DEV-41"] = []github.MergedPull{{Number: 12, URL: "https://github.com/o/r/pull/12", Title: "fix(billing): close the leak (DEV-41)",
		Head: "afm/dev-41", MergeCommit: "abc", MergedBy: "ann", MergedAt: time.Now().Add(time.Minute)}}
	merges.mu.Unlock()
	f.b.sweep(ctx)

	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-40"); tk.State != scheduler.StateResumed {
		t.Fatalf("DEV-40 = %q waiting %q after DEV-41 merged, want resumed", tk.State, tk.Waits)
	}
	rs, err := f.st.ListResumes(ctx, "DEV-40")
	if err != nil || len(rs) != 1 {
		t.Fatalf("resumes = %+v, %v; want one", rs, err)
	}
	if r := rs[0]; r.Ref != waitRef || !strings.Contains(r.Note, "DEV-41 merged") || !strings.Contains(r.Note, "How does DEV-40 get past the leak") ||
		!strings.Contains(r.Note, "the fix is small") {
		t.Errorf("resume = %+v, want it from %s with the decision and its note", r, waitRef)
	}
	if !slices.Contains(q.moves, "DEV-40 Todo") {
		t.Errorf("tracker moves = %q, want DEV-40 back to Todo", q.moves)
	}

	f.b.sweep(ctx)
	if rs, _ := f.st.ListResumes(ctx, "DEV-40"); len(rs) != 1 {
		t.Errorf("resumes = %d after another sweep, want still one", len(rs))
	}
}

// The run holding DEV-40 stopped: Home still says what it waits for, as
// the sweep resumes it on the merge whatever its run's state.
func TestHomeShowsAMergeWaitInAStoppedRun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	d := heldForMerge(t, f)
	if err := f.st.SetRunState(context.Background(), f.run.ID, store.RunStopped); err != nil {
		t.Fatal(err)
	}
	want := scheduler.DecisionMergeWaits("DEV-41", d.ID)
	if n := epicNeeds(t, f); !slices.ContainsFunc(n.Items, func(it api.NeedItem) bool { return it.Ticket == "DEV-40" && it.Text == want }) {
		t.Errorf("Home needs = %+v, want DEV-40 saying %q", n.Items, want)
	}
}

// A ticket waited for that afm merged itself resumes the held one without
// asking GitHub.
func TestAHeldTicketResumesWhenAfmMergedTheTicketItWaitsFor(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	heldForMerge(t, f)
	merges := &fakeMerges{found: map[string][]github.MergedPull{}}
	waitSweep(f, merges)
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-41", State: scheduler.StateDone, Branch: "afm/dev-41", PR: 12}); err != nil {
		t.Fatal(err)
	}

	f.b.sweep(ctx)
	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-40"); tk.State != scheduler.StateResumed {
		t.Fatalf("DEV-40 = %q waiting %q, want resumed once afm merged DEV-41", tk.State, tk.Waits)
	}
}

// A person merging DEV-41 through afm resumes DEV-40 as the merge ends,
// with no other step, not at the next sweep minutes later.
func TestAnAfmMergeResumesTheTicketHeldForItAtOnce(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	heldForMerge(t, f)
	// GitHub lists the pull request as merged once afm merges it.
	waitSweep(f, &fakeMerges{found: map[string][]github.MergedPull{"search DEV-41": {{Number: 12, URL: "u12", Title: "Leak fix (DEV-41)",
		Head: "afm/dev-41", MergeCommit: "m12", MergedBy: "ann", MergedAt: time.Now().Add(time.Minute)}}}})
	f.prs.set(func(p *fakePRs) {
		p.pulls[12] = github.Pull{Number: 12, State: github.Open, HeadSHA: "h12", URL: "u12", Title: "Leak fix (DEV-41)", MergeState: "clean"}
	})
	ctx := context.Background()
	if _, err := f.b.Merge(ctx, api.RunRef(f.run.ID), "DEV-41", api.MergeOptions{By: "ann"}); err != nil {
		t.Fatalf("merge DEV-41: %v", err)
	}
	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-40"); tk.State != scheduler.StateResumed {
		t.Fatalf("DEV-40 = %q waiting %q once afm merged DEV-41, want resumed at once", tk.State, tk.Waits)
	}
}

// slowQueue is a tracker that takes a moment to answer each call.
type slowQueue struct{ q *fakeQueue }

func (s slowQueue) MoveTo(ctx context.Context, key, target string) error {
	time.Sleep(50 * time.Millisecond)
	return s.q.MoveTo(ctx, key, target)
}

func (s slowQueue) Comment(ctx context.Context, key, body string) error {
	time.Sleep(50 * time.Millisecond)
	return s.q.Comment(ctx, key, body)
}

// Merges close together, and a merge during a sweep, each look for held
// tickets to resume: they take turns, so DEV-40 is resumed once, with one
// tracker move, however many look at once.
func TestHeldTicketsAreResumedOnceWhenMergesAndSweepsLookAtOnce(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	heldForMerge(t, f)
	q := waitSweep(f, &fakeMerges{found: map[string][]github.MergedPull{"search DEV-41": {{Number: 12, URL: "u12", Title: "Leak fix (DEV-41)",
		Head: "afm/dev-41", MergeCommit: "m12", MergedBy: "ann", MergedAt: time.Now().Add(time.Minute)}}}})
	// A tracker as slow as a real one leaves time for another look to find
	// DEV-40 still held.
	f.b.cfg.Queue = func() (ticketQueue, error) { return slowQueue{q}, nil }
	ctx := context.Background()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { _ = f.b.resumeMergeWaits(ctx) })
	}
	wg.Wait()
	if rs, _ := f.st.ListResumes(ctx, "DEV-40"); len(rs) != 1 {
		t.Errorf("resumes = %d, want one", len(rs))
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if n := slices.Index(q.moves, "DEV-40 Todo"); n < 0 || slices.Index(q.moves[n+1:], "DEV-40 Todo") >= 0 {
		t.Errorf("tracker moves = %q, want DEV-40 back to Todo once", q.moves)
	}
}

// DEV-41's pull request is closed without merging: DEV-40 stays held, and
// Home says why, for a person to decide; later sweeps leave it so.
func TestAHeldTicketStaysHeldWhenTheTicketItWaitsForCloses(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	d := heldForMerge(t, f)
	merges := &fakeMerges{found: map[string][]github.MergedPull{}, states: map[int]github.State{12: github.Closed}}
	waitSweep(f, merges)
	ctx := context.Background()

	f.b.sweep(ctx)
	f.b.sweep(ctx)
	want := scheduler.ClosedMergeWaits("DEV-41", d.ID, "DEV-41's pull request #12 was closed without merging")
	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-40"); tk.State != scheduler.StateHeld || tk.Waits != want {
		t.Fatalf("DEV-40 = %q waiting %q, want held waiting %q", tk.State, tk.Waits, want)
	}
	if rs, _ := f.st.ListResumes(ctx, "DEV-40"); len(rs) != 0 {
		t.Errorf("resumes = %+v, want none", rs)
	}
	if n := epicNeeds(t, f); !slices.ContainsFunc(n.Items, func(it api.NeedItem) bool { return it.Ticket == "DEV-40" && it.Text == want }) {
		t.Errorf("Home needs = %+v, want DEV-40 saying %q", n.Items, want)
	}
}
