package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fakeMerges answers merged pull request listings by head, or by search
// text when there is no head.
type fakeMerges struct {
	mu     sync.Mutex
	repo   string
	found  map[string][]github.MergedPull
	states map[int]github.State // pull request states State reports; open when not given
	asked  []string
}

func (f *fakeMerges) State(_ context.Context, number int) (github.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return github.Status{State: cmp.Or(f.states[number], github.Open)}, nil
}

func (f *fakeMerges) FindMerged(_ context.Context, head, text string) ([]github.MergedPull, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := "search " + text
	if head != "" {
		q = "head " + head
	}
	f.asked = append(f.asked, q)
	return f.found[q], nil
}

// fakeMover is a tracker that records the moves and comments it is asked
// for.
type fakeMover struct {
	mu       sync.Mutex
	status   map[string]string
	moves    []string
	comments []string
	gets     int // Get calls
	lists    int // ListReady calls
}

func (f *fakeMover) Get(_ context.Context, key string) (tracker.Ticket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets++
	return tracker.Ticket{Key: key, Status: f.status[key]}, nil
}

// ListReady lists a keyed query's tickets with their statuses, each left
// out as not in the ready status, and those it does not have as unreadable.
func (f *fakeMover) ListReady(_ context.Context, q tracker.Query) (tracker.ReadySet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	var set tracker.ReadySet
	for _, k := range q.Keys {
		s, ok := f.status[k]
		if !ok {
			set.LeftOut = append(set.LeftOut, tracker.Held{Ticket: tracker.Ticket{Key: k}, Reason: tracker.ReasonUnreadable})
			continue
		}
		set.LeftOut = append(set.LeftOut, tracker.Held{Ticket: tracker.Ticket{Key: k, Status: s}, Reason: "it is in " + s})
	}
	return set, nil
}

func (f *fakeMover) calls() (gets, lists int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gets, f.lists
}

func (f *fakeMover) MoveTo(_ context.Context, key, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.moves = append(f.moves, key+" to "+target)
	f.status[key] = target
	return nil
}

func (f *fakeMover) Comment(_ context.Context, key, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.comments = append(f.comments, key+": "+body)
	return nil
}

// A person finished DEV-127 by hand after a run held it, and merged its
// pull request on GitHub; DEV-128 stalled, and a second pull request on its
// branch merged. afm notices both, marks them done, moves them to the
// tracker's done status as for any merge and takes them out of the inbox.
// DEV-129 has no merged pull request of its own, only one for DEV-1290, so
// it stays held. DEV-130 merged in an earlier run and was reopened: its
// branch's pull requests merged before this run held it, so it stays held.
func TestSweepMarksAHeldTicketMergedByHandDone(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	held := runWith(t, f.st, store.RunFinished,
		store.Ticket{Key: "DEV-127", State: scheduler.StateHeld},
		store.Ticket{Key: "DEV-128", State: scheduler.StateStalled, Branch: "afm/dev-128", PR: 20, Attempts: 2},
		store.Ticket{Key: "DEV-129", State: scheduler.StateHeld},
		store.Ticket{Key: "DEV-130", State: scheduler.StateHeld, Branch: "afm/dev-130"})
	after, before := time.Now().Add(time.Hour), time.Now().Add(-24*time.Hour)
	merges := &fakeMerges{found: map[string][]github.MergedPull{
		"search DEV-127": {{Number: 114, URL: "https://github.com/o/r/pull/114", Title: "feat(ui): architect decisions (DEV-127)",
			Head: "dev-127-by-hand", MergeCommit: "d8028c1", MergedBy: "ann", MergedAt: after}},
		"head afm/dev-128": {{Number: 21, URL: "https://github.com/o/r/pull/21", Title: "fix it", Head: "afm/dev-128",
			MergeCommit: "abc123", MergedBy: "bob", MergedAt: after}},
		"search DEV-129":   {{Number: 30, Title: "feat: other (DEV-1290)", Head: "afm/dev-1290", MergeCommit: "f00", MergedAt: after}},
		"head afm/dev-130": {{Number: 40, Title: "feat: first go (DEV-130)", Head: "afm/dev-130", MergeCommit: "e1", MergedAt: before}},
		"search DEV-130":   {{Number: 40, Title: "feat: first go (DEV-130)", Head: "afm/dev-130", MergeCommit: "e1", MergedAt: before}},
	}}
	mover := &fakeMover{status: map[string]string{"DEV-127": "Todo", "DEV-128": "Done", "DEV-129": "Todo", "DEV-130": "Todo"}}
	f.b.cfg.Merges = func(repo string) (mergeFinder, error) { merges.repo = repo; return merges, nil }
	f.b.cfg.Mover = func() (ticketMover, error) { return mover, nil }

	f.b.sweep(ctx)

	checkTickets(t, f.st, held.ID, map[string]store.Ticket{
		"DEV-127": {State: scheduler.StateDone, Branch: "dev-127-by-hand", PR: 114},
		"DEV-128": {State: scheduler.StateDone, Branch: "afm/dev-128", PR: 21, Attempts: 2},
		"DEV-129": {State: scheduler.StateHeld},
		"DEV-130": {State: scheduler.StateHeld, Branch: "afm/dev-130"},
	})
	// DEV-128 was already done in the tracker, so only DEV-127 moves.
	if want := []string{"DEV-127 to Done"}; !slices.Equal(mover.moves, want) {
		t.Errorf("tracker moves = %q, want %q", mover.moves, want)
	}
	if len(mover.comments) != 1 || !strings.Contains(mover.comments[0], "https://github.com/o/r/pull/114") ||
		!strings.Contains(mover.comments[0], "d8028c1") {
		t.Errorf("tracker comments = %q, want one naming pull request 114 and its commit", mover.comments)
	}
	if merges.repo != "o/r" {
		t.Errorf("asked GitHub of %q, want o/r", merges.repo)
	}

	if left := inboxTickets(t, f.b, held.ID); !slices.Equal(left, []string{"DEV-129", "DEV-130"}) {
		t.Errorf("inbox tickets = %q, want only DEV-129 and DEV-130", left)
	}
	checkNoticed(t, f.b, held.ID,
		mergeNoticed{PR: 114, URL: "https://github.com/o/r/pull/114", Commit: "d8028c1", By: "ann", Was: scheduler.StateHeld})

	// A second sweep finds nothing new to do.
	f.b.sweep(ctx)
	if len(mover.moves) != 1 || len(mover.comments) != 1 {
		t.Errorf("second sweep moved %q and commented %q again", mover.moves, mover.comments)
	}
	checkNoticed(t, f.b, held.ID,
		mergeNoticed{PR: 114, URL: "https://github.com/o/r/pull/114", Commit: "d8028c1", By: "ann", Was: scheduler.StateHeld})
}

// runWith records a run of o/r in state with the tickets, and returns it.
func runWith(t *testing.T, st *store.Store, state string, tickets ...store.Ticket) store.Run {
	t.Helper()
	ctx := context.Background()
	r, err := st.CreateRun(ctx, store.Run{Epic: "UI", StartedBy: "n", State: state, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tickets {
		tk.RunID = r.ID
		if err := st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// checkTickets compares the run's tickets' state, branch, pull request and
// attempts with want's.
func checkTickets(t *testing.T, st *store.Store, runID int64, want map[string]store.Ticket) {
	t.Helper()
	for key, w := range want {
		got, err := st.GetTicket(context.Background(), runID, key)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != w.State || got.Branch != w.Branch || got.PR != w.PR || got.Attempts != w.Attempts {
			t.Errorf("%s = %+v, want %+v", key, got, w)
		}
	}
}

// inboxTickets are the tickets the run's inbox items name.
func inboxTickets(t *testing.T, b *backend, runID int64) []string {
	t.Helper()
	items, err := b.Inbox(context.Background(), api.RunRef(runID))
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, it := range items {
		keys = append(keys, it.Ticket)
	}
	return keys
}

// checkNoticed checks DEV-127's timeline has the one merge afm noticed,
// and its page shows the merge commit as for any merge.
func checkNoticed(t *testing.T, b *backend, runID int64, want mergeNoticed) {
	t.Helper()
	ctx := context.Background()
	const key = "DEV-127"
	evs, err := b.st.ListSubjectEvents(ctx, runID, key, EventMergeNoticed)
	if err != nil || len(evs) != 1 {
		t.Fatalf("merge noticed events = %+v, %v; want one", evs, err)
	}
	var got mergeNoticed
	if err := json.Unmarshal([]byte(evs[0].Body), &got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("event body = %+v, want %+v", got, want)
	}
	tk, err := b.Ticket(ctx, api.RunRef(runID), key)
	if err != nil || tk.MergeCommit != want.Commit {
		t.Errorf("ticket page merge commit = %q, %v; want %s", tk.MergeCommit, err, want.Commit)
	}
}

func TestNamesTheTicket(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		s    string
		want bool
	}{
		{"feat(ui): architect decisions (DEV-127)", true},
		{"afm/dev-127-a-held-ticket", true},
		{"DEV-127", true},
		{"dev-127", true},
		{"feat: other (DEV-1270)", false},
		{"XNAR-127", false},
		{"DEV-12 and DEV-127", true},
		{"", false},
	} {
		if got := names(tt.s, "DEV-127"); got != tt.want {
			t.Errorf("names(%q) = %v, want %v", tt.s, got, tt.want)
		}
	}
}

func TestDays(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{7 * 24 * time.Hour: "7 days", 36 * time.Hour: "36 hours", 72 * time.Hour: "3 days"} {
		if got := days(d); got != want {
			t.Errorf("days(%v) = %q, want %q", d, got, want)
		}
	}
}

// The server's sweep runs at once, and stopping it waits for it to end.
func TestStartSweepRunsAndStops(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-40", State: scheduler.StateHeld}); err != nil {
		t.Fatal(err)
	}
	merges := &fakeMerges{}
	f.b.cfg.Merges = func(string) (mergeFinder, error) { return merges, nil }
	stop := f.b.startSweep(ctx, time.Hour)
	eventually(func() bool {
		merges.mu.Lock()
		defer merges.mu.Unlock()
		return len(merges.asked) > 0
	})
	stop()
	if len(merges.asked) == 0 {
		t.Error("the sweep never asked GitHub about the held ticket")
	}
}

// A ticket whose tracker cannot be moved stays held, so a later sweep
// tries again rather than leaving the tracker behind afm.
func TestSweepKeepsATicketHeldWhenTheTrackerFails(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-40", State: scheduler.StateHeld, Branch: "afm/dev-40"}); err != nil {
		t.Fatal(err)
	}
	merges := &fakeMerges{found: map[string][]github.MergedPull{
		"head afm/dev-40": {{Number: 5, Head: "afm/dev-40", MergeCommit: "c0", MergedAt: time.Now().Add(time.Hour)}},
	}}
	opened := false
	f.b.cfg.Merges = func(string) (mergeFinder, error) { return merges, nil }
	f.b.cfg.Mover = func() (ticketMover, error) { opened = true; return nil, fmt.Errorf("no LINEAR_API_KEY") }

	f.b.sweep(ctx)

	got, err := f.st.GetTicket(ctx, f.run.ID, "DEV-40")
	if !opened {
		t.Error("the sweep never tried the tracker for the merged ticket")
	}
	if err != nil || got.State != scheduler.StateHeld {
		t.Errorf("DEV-40 = %+v, %v; want still held", got, err)
	}
}

// A waiting plan whose run a later plan replaced, even one already approved
// and building, leaves the inbox, as does one older than the set age; both
// stay readable as superseded, saying why, and their timeline says so once.
func TestSupersededPlansLeaveTheInbox(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	old := plannedRun(t, f.st, "Next", plan.Ticket{Key: "DEV-50"})
	later := plannedRun(t, f.st, "Next", plan.Ticket{Key: "DEV-50"})
	if err := f.st.ApprovePlan(ctx, later.ID, "n"); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRunState(ctx, later.ID, store.RunRunning); err != nil {
		t.Fatal(err)
	}
	stale := plannedRun(t, f.st, "Stale", plan.Ticket{Key: "DEV-70"})

	if got := waitingPlanRuns(t, f.b); !slices.Equal(got, []int64{stale.ID}) {
		t.Errorf("waiting plans = %v, want only run %d", got, stale.ID)
	}
	checkSuperseded(t, f.b, old.ID, fmt.Sprintf("replaced by run %d's plan", later.ID))

	// Eight days on, the plan nobody approved is past the default age.
	f.b.cfg.Now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
	if got := waitingPlanRuns(t, f.b); len(got) != 0 {
		t.Errorf("waiting plans after 8 days = %v, want none", got)
	}
	checkSuperseded(t, f.b, stale.ID, "waited more than 7 days for approval")
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(stale.ID), "ann"); err == nil {
		t.Error("approving a superseded plan succeeded, want a conflict")
	}

	f.b.sweep(ctx)
	f.b.sweep(ctx)
	for _, r := range []store.Run{old, stale} {
		checkNoticedOnce(t, f.b, r.ID)
	}
	v, err := f.b.RunPlan(ctx, api.RunRef(later.ID))
	if err != nil || v.State != api.PlanApproved || len(v.Timeline) != 0 {
		t.Errorf("approved plan = %q, timeline %v, %v; want approved, nothing noticed", v.State, v.Timeline, err)
	}
}

// waitingPlanRuns are the runs whose plans the inbox lists.
func waitingPlanRuns(t *testing.T, b *backend) []int64 {
	t.Helper()
	items, err := b.Inbox(context.Background(), api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, it := range items {
		if it.Kind == "plan" {
			ids = append(ids, it.RunID)
		}
	}
	return ids
}

// checkSuperseded checks the run's plan reads as superseded, saying why.
func checkSuperseded(t *testing.T, b *backend, runID int64, why string) {
	t.Helper()
	v, err := b.RunPlan(context.Background(), api.RunRef(runID))
	if err != nil || v.State != api.PlanSuperseded || v.Superseded != why {
		t.Errorf("run %d plan = %q (%q), %v; want superseded, %q", runID, v.State, v.Superseded, err, why)
	}
}

// checkNoticedOnce checks the plan's timeline has one step, afm noticing
// it was superseded and why.
func checkNoticedOnce(t *testing.T, b *backend, runID int64) {
	t.Helper()
	v, err := b.RunPlan(context.Background(), api.RunRef(runID))
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Timeline) != 1 || v.Timeline[0].Kind != EventPlanSuperseded || v.Timeline[0].Text != v.Superseded {
		t.Errorf("run %d timeline = %+v, want one superseded step saying %q", runID, v.Timeline, v.Superseded)
	}
}

// A held ticket in a run's second repo is looked for in that repo: its
// pull request numbers are that repo's, not the run's own.
func TestSweepLooksForAMergeInTheTicketsRepo(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	held := runWith(t, f.st, store.RunFinished,
		store.Ticket{Key: "DEV-1", State: scheduler.StateHeld},
		store.Ticket{Key: "DEV-2", State: scheduler.StateHeld, Repo: "o/web"})
	after := time.Now().Add(time.Hour)
	merged := []github.MergedPull{{Number: 7, Title: "feat: web (DEV-2)", Head: "dev-2", MergeCommit: "w7", MergedAt: after}}
	byRepo := map[string]*fakeMerges{
		"o/r":   {found: map[string][]github.MergedPull{}},
		"o/web": {found: map[string][]github.MergedPull{"search DEV-2": merged}},
	}
	f.b.cfg.Merges = func(repo string) (mergeFinder, error) {
		m, ok := byRepo[repo]
		if !ok {
			return nil, fmt.Errorf("no repo %s", repo)
		}
		return m, nil
	}
	f.b.cfg.Mover = func() (ticketMover, error) { return &fakeMover{status: map[string]string{}}, nil }

	f.b.sweep(ctx)

	checkTickets(t, f.st, held.ID, map[string]store.Ticket{
		"DEV-1": {State: scheduler.StateHeld},
		"DEV-2": {State: scheduler.StateDone, Branch: "dev-2", PR: 7},
	})
	if got := byRepo["o/r"].asked; !slices.Equal(got, []string{"search DEV-1"}) {
		t.Errorf("asked o/r %q, want only DEV-1", got)
	}
	if got := byRepo["o/web"].asked; !slices.Equal(got, []string{"search DEV-2"}) {
		t.Errorf("asked o/web %q, want only DEV-2", got)
	}
}
