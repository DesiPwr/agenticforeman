package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// failingMover is a tracker whose moves fail with err, after which a ticket
// reads back as readsBack when that is set, as a tracker can: asked to move
// a ticket a tester had moved on, it read back as "Done".
type failingMover struct {
	*fakeMover
	mu        sync.Mutex
	err       error
	readsBack string
	tries     int
}

func (f *failingMover) MoveTo(_ context.Context, key, target string) error {
	f.mu.Lock()
	f.tries++
	f.mu.Unlock()
	f.fakeMover.mu.Lock()
	defer f.fakeMover.mu.Unlock()
	if f.readsBack != "" {
		f.status[key] = f.readsBack
	}
	return fmt.Errorf("move %s to %s: %w", key, target, f.err)
}

func (f *failingMover) moveTries() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tries
}

// heldMergedFixture is a run holding DEV-127, whose pull request #114
// merged outside afm, and a tracker that has it in status.
func heldMergedFixture(t *testing.T, mover ticketMover) (*backendFixture, store.Run) {
	t.Helper()
	f := newBackendFixture(t)
	held := runWith(t, f.st, store.RunFinished, store.Ticket{Key: "DEV-127", State: scheduler.StateHeld})
	merges := &fakeMerges{found: map[string][]github.MergedPull{
		"search DEV-127": {{Number: 114, URL: "https://github.com/o/r/pull/114", Title: "fix (DEV-127)",
			Head: "dev-127", MergeCommit: "d8028c1", MergedBy: "ann", MergedAt: time.Now().Add(time.Hour)}},
	}}
	f.b.cfg.Merges = func(string) (mergeFinder, error) { return merges, nil }
	f.b.cfg.Mover = func() (ticketMover, error) { return mover, nil }
	return f, held
}

var wantDEV127Merged = mergeNoticed{PR: 114, URL: "https://github.com/o/r/pull/114", Commit: "d8028c1", By: "ann", Was: scheduler.StateHeld}

// A held ticket merged outside afm whose tracker status is past afm's own
// statuses is left as it is in the tracker, and its merge is recorded: a
// tester has moved it on. One still in afm's statuses is moved
// once.
func TestAMergeLeavesATicketPastAfmsStatusesAlone(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		status string
		moves  []string
	}{
		{status: "Done"},
		{status: "IN QA"},
		{status: "Closed"},
		{status: "Todo", moves: []string{"DEV-127 to Done"}},
		{status: "In Progress", moves: []string{"DEV-127 to Done"}},
		{status: "In Review", moves: []string{"DEV-127 to Done"}},
	} {
		t.Run(tt.status, func(t *testing.T) {
			t.Parallel()
			mover := &fakeMover{status: map[string]string{"DEV-127": tt.status}}
			f, held := heldMergedFixture(t, mover)
			for range 2 {
				f.b.sweep(context.Background())
			}
			wantMoves(t, mover, tt.moves)
			checkTickets(t, f.st, held.ID, map[string]store.Ticket{"DEV-127": {State: scheduler.StateDone, Branch: "dev-127", PR: 114}})
			checkNoticed(t, f.b, held.ID, wantDEV127Merged)
		})
	}
}

// pastStatuses is afm's own statuses' complement: Done, a later QA status
// and a closed one are past them; the ready, building and review statuses
// and an unknown one are not.
func TestPastAfmsStatuses(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	s := f.b.cfg.Pack.Statuses
	for status, want := range map[string]bool{
		"Done": true, "done": true, "IN QA": true, "Closed": true,
		"Todo": false, "in progress": false, "In Review": false, "": false,
	} {
		if got := pastAfm(s, status); got != want {
			t.Errorf("pastAfm(%q) = %v, want %v", status, got, want)
		}
	}
}

// A move whose read-back fails with the ticket in a status past
// afm'sstill records the merge: the ticket leaves held, and the next
// sweep makes no tracker call for it.
func TestAFailedReadBackPastAfmsStatusesRecordsTheMerge(t *testing.T) {
	t.Parallel()
	mover := &failingMover{fakeMover: &fakeMover{status: map[string]string{"DEV-127": "In Review"}},
		err: errors.New(`reads back as "Done"`), readsBack: "Done"}
	f, held := heldMergedFixture(t, mover)
	ctx := context.Background()
	f.b.sweep(ctx)
	checkTickets(t, f.st, held.ID, map[string]store.Ticket{"DEV-127": {State: scheduler.StateDone, Branch: "dev-127", PR: 114}})
	checkNoticed(t, f.b, held.ID, wantDEV127Merged)
	gets, _ := mover.calls()
	f.b.sweep(ctx)
	if again, _ := mover.calls(); again != gets || mover.moveTries() != 1 {
		t.Errorf("second sweep: tracker reads %d then %d, moves tried %d; want no tracker call", gets, again, mover.moveTries())
	}
}

// A move that keeps failing for another reason is tried moveTries sweeps,
// then put to the operator once as a decision naming the ticket and the
// error; later sweeps leave it to them.
func TestAMoveThatKeepsFailingIsPutToTheOperatorOnce(t *testing.T) {
	t.Parallel()
	mover := &failingMover{fakeMover: &fakeMover{status: map[string]string{"DEV-127": "In Review"}},
		err: errors.New("jira is down")}
	f, held := heldMergedFixture(t, mover)
	ctx := context.Background()
	for range moveTries + 3 {
		f.b.sweep(ctx)
	}
	if got := mover.moveTries(); got != moveTries {
		t.Errorf("moves tried %d, want %d", got, moveTries)
	}
	ds := moveDecisions(t, f, "DEV-127")
	if len(ds) != 1 {
		t.Fatalf("decisions %+v, want one", ds)
	}
	d := ds[0]
	if d.RunID != held.ID || d.Kind != store.PersonDecisionOperator || !strings.Contains(d.Question, "DEV-127") ||
		!strings.Contains(d.Question, "jira is down") {
		t.Errorf("decision = %+v, want the operator's, naming DEV-127 and the error", d)
	}
	checkTickets(t, f.st, held.ID, map[string]store.Ticket{"DEV-127": {State: scheduler.StateHeld}})

	// Answered "record it", the next sweep records the merge with no move.
	if _, err := decision.Answer(ctx, f.st, d.ID, "1", "", "naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	f.b.sweep(ctx)
	if got := mover.moveTries(); got != moveTries {
		t.Errorf("moves tried %d after the answer, want still %d", got, moveTries)
	}
	checkTickets(t, f.st, held.ID, map[string]store.Ticket{"DEV-127": {State: scheduler.StateDone, Branch: "dev-127", PR: 114}})
	checkNoticed(t, f.b, held.ID, wantDEV127Merged)
	if d, err := f.st.PersonDecisionByID(ctx, d.ID); err != nil || d.AppliedAt.IsZero() {
		t.Errorf("decision %+v, %v; want it applied", d, err)
	}
}

// Answered "try again", the move is tried moveTries more sweeps before a
// second decision.
func TestAMoveDecisionAnsweredTryAgainRetries(t *testing.T) {
	t.Parallel()
	mover := &failingMover{fakeMover: &fakeMover{status: map[string]string{"DEV-127": "In Review"}},
		err: errors.New("jira is down")}
	f, _ := heldMergedFixture(t, mover)
	ctx := context.Background()
	for range moveTries {
		f.b.sweep(ctx)
	}
	ds := moveDecisions(t, f, "DEV-127")
	if len(ds) != 1 {
		t.Fatalf("decisions %+v, want one", ds)
	}
	if _, err := decision.Answer(ctx, f.st, ds[0].ID, "2", "", "naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	for range moveTries + 2 {
		f.b.sweep(ctx)
	}
	if got := mover.moveTries(); got != 2*moveTries {
		t.Errorf("moves tried %d, want %d", got, 2*moveTries)
	}
	if ds := moveDecisions(t, f, "DEV-127"); len(ds) != 2 {
		t.Errorf("decisions %+v, want a second one", ds)
	}
}

// trackerWith gives f a tracker with key in status, whose moves fail with
// err, leaving readsBack, when err is set.
func trackerWith(f *backendFixture, key, status string, err error, readsBack string) (*fakeMover, *failingMover) {
	fake := &fakeMover{status: map[string]string{key: status}}
	failing := &failingMover{fakeMover: fake, err: err, readsBack: readsBack}
	var mover ticketMover = fake
	if err != nil {
		mover = failing
	}
	f.b.cfg.Mover = func() (ticketMover, error) { return mover, nil }
	return fake, failing
}

// moveDecisions are afm's decisions about moving key in the tracker.
func moveDecisions(t *testing.T, f *backendFixture, key string) []store.PersonDecision {
	t.Helper()
	ds, err := f.st.TicketPersonDecisions(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.PersonDecision
	for _, d := range ds {
		if isMoveDecision(d) {
			out = append(out, d)
		}
	}
	return out
}

// recordPRMerge's move, through moveDoneIfNewest, leaves a ticket past
// afm's statuses alone and records its merge; a failed read-back past them
// records it too; and one that keeps failing is put to the operator once.
func TestAReviewMergeMovesAsAHeldOneDoes(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		status    string
		err       error  // every move fails with it
		readsBack string // the status a failed move leaves
		tries     int    // moves tried, failed or not
		done      bool
		decisions int
	}{
		{name: "in QA", status: "IN QA", done: true},
		{name: "in review", status: "In Review", tries: 1, done: true},
		{name: "read back past", status: "In Review", err: errors.New(`reads back as "IN QA"`), readsBack: "IN QA", tries: 1, done: true},
		{name: "keeps failing", status: "In Review", err: errors.New("jira is down"), tries: moveTries, decisions: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := writerFixture(t, scheduler.StateReview)
			fake, failing := trackerWith(h.backendFixture, "DEV-31", tt.status, tt.err, tt.readsBack)
			mergeOutside(h)
			ctx := context.Background()
			for range moveTries + 2 {
				_ = h.b.noticePRMerges(ctx)
			}
			if tries := len(fake.moves) + failing.moveTries(); tries != tt.tries {
				t.Errorf("moves tried %d, want %d", tries, tt.tries)
			}
			got, err := h.st.GetTicket(ctx, h.run.ID, "DEV-31")
			if err != nil || (got.State == scheduler.StateDone) != tt.done {
				t.Errorf("DEV-31 = %+v, %v; want done %v", got, err, tt.done)
			}
			if ds := moveDecisions(t, h.backendFixture, "DEV-31"); len(ds) != tt.decisions {
				t.Errorf("decisions %+v, want %d", ds, tt.decisions)
			}
		})
	}
}
