package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// countingTracker counts the tracker calls an epic page makes. ListReady
// waits while hold is set and fails while fail is set.
type countingTracker struct {
	ticketEditor
	inner readyLister
	lists atomic.Int32
	gets  atomic.Int32

	mu   sync.Mutex
	hold chan struct{}
	fail error
}

func (c *countingTracker) ListReady(ctx context.Context, q tracker.Query) (tracker.ReadySet, error) {
	c.lists.Add(1)
	c.mu.Lock()
	hold, fail := c.hold, c.fail
	c.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return tracker.ReadySet{}, ctx.Err() //nolint:wrapcheck // a test double
		}
	}
	if fail != nil {
		return tracker.ReadySet{}, fail
	}
	return c.inner.ListReady(ctx, q) //nolint:wrapcheck // a test double
}

func (c *countingTracker) Get(ctx context.Context, key string) (tracker.Ticket, error) {
	c.gets.Add(1)
	return c.ticketEditor.Get(ctx, key) //nolint:wrapcheck // a test double
}

// slow makes ListReady wait until the returned func is called.
func (c *countingTracker) slow() func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hold = make(chan struct{})
	h := c.hold
	return sync.OnceFunc(func() {
		c.mu.Lock()
		c.hold = nil
		c.mu.Unlock()
		close(h)
	})
}

func (c *countingTracker) failWith(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fail = err
}

// manyWrites drafts n tickets, the first carrying requirement 1 and the
// rest requirement 2.
func manyWrites(n int) map[string]map[string]string {
	var ts, rest []string
	for i := 1; i <= n; i++ {
		clause := "shop@v1.0#2.s1"
		if i == 1 {
			clause = "shop@v1.0#1.s1"
		} else {
			rest = append(rest, fmt.Sprintf("%q", fmt.Sprintf("T%d", i)))
		}
		ts = append(ts, fmt.Sprintf(`{"id": "T%d", "title": "Part %d", "kind": "consumer", "repo": "shop", "size": "S",
			"criteria": ["Part %d works."], "clauses": [%q]}`, i, i, i, clause))
	}
	return map[string]map[string]string{
		intake.RoleReview: {intake.QuestionsFile: noQuestions},
		intake.RoleDraft: {
			intake.DraftsFile: `{"tickets": [` + strings.Join(ts, ",") + `]}`,
			intake.LedgerFile: `{"clauses": [{"clause": "shop@v1.0#1.s1", "status": "carried", "tickets": ["T1"]},
				{"clause": "shop@v1.0#2.s1", "status": "carried", "tickets": [` + strings.Join(rest, ",") + `]}]}`,
		},
	}
}

// countedEpic is an epic of n created tickets whose tracker calls are
// counted, with a clock the test moves.
func countedEpic(t *testing.T, n int) (*epicFixture, *countingTracker, *time.Time) {
	t.Helper()
	f := newEpicFixture(t, noQuestions)
	f.agents.writes = manyWrites(n)
	ct := &countingTracker{ticketEditor: f.tr, inner: f.tr}
	f.b.cfg.Editor = func() (ticketEditor, error) { return ct, nil }
	f.b.cfg.Ready = func(pack.Pack) (readyLister, error) { return ct, nil }
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	f.b.statuses.now = func() time.Time { return now }
	f.start(t)
	if a := f.approveAll(t); len(a.Created) != n {
		t.Fatalf("created %d tickets; want %d", len(a.Created), n)
	}
	ct.lists.Store(0)
	ct.gets.Store(0)
	return f, ct, &now
}

// An epic of 25 tickets reads their statuses in one tracker call, keeps
// them for two minutes, and Refresh reads them again at once.
func TestEpicStatusesAreReadInOneCallAndCached(t *testing.T) {
	t.Parallel()
	f, ct, now := countedEpic(t, 25)
	f.move(t, "SHOP-3", "Done")
	f.move(t, "SHOP-4", "QA Passed")

	e := f.epic(t)
	if e.Created != 25 || e.Built != 2 || e.CountsAt == nil || e.CountsRefreshing {
		t.Fatalf("epic = %+v; want 25 created, 2 built, counts read", e.EpicRow)
	}
	if ct.lists.Load() != 1 || ct.gets.Load() != 0 {
		t.Fatalf("tracker calls: %d lists, %d gets; want one list and no gets", ct.lists.Load(), ct.gets.Load())
	}
	rows, err := f.b.Epics(context.Background())
	if err != nil || len(rows) != 1 || rows[0].Built != 2 {
		t.Fatalf("Epics = %+v, %v; want the cached count", rows, err)
	}
	if ct.lists.Load() != 1 {
		t.Errorf("a second read within two minutes called the tracker: %d lists", ct.lists.Load())
	}

	f.move(t, "SHOP-5", "Done")
	e, err = f.b.RefreshEpic(context.Background(), shopEpic)
	if err != nil || e.Built != 3 || ct.lists.Load() != 2 {
		t.Fatalf("refresh = %+v, %v, %d lists; want 3 built from one more call", e.EpicRow, err, ct.lists.Load())
	}

	*now = now.Add(3 * time.Minute)
	if e = f.epic(t); ct.lists.Load() != 3 || e.Built != 3 {
		t.Errorf("after three minutes: %d lists, %+v; want the statuses read again", ct.lists.Load(), e.EpicRow)
	}
	if ct.gets.Load() != 0 {
		t.Errorf("the epic page called Get %d times", ct.gets.Load())
	}
}

// A slow tracker never holds the page: it answers at once with the counts
// last known, says they are being refreshed, and has them once the read ends.
func TestEpicPagesDoNotWaitOnASlowTracker(t *testing.T) {
	t.Parallel()
	f, ct, _ := countedEpic(t, 3)
	release := ct.slow()
	t.Cleanup(release)
	// Each page answers within 300 ms: its wait for a read is under that,
	// and with the tracker stuck it answers once the wait is over.
	if statusWait >= 300*time.Millisecond {
		t.Errorf("pages wait %v for a read; want under 300 ms", statusWait)
	}
	f.b.statuses.wait = 0

	ctx := context.Background()
	e, err := f.b.Epic(ctx, shopEpic)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := f.b.Epics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !e.CountsRefreshing || e.CountsAt != nil || e.Created != 3 || len(rows) != 1 || !rows[0].CountsRefreshing {
		t.Fatalf("epic = %+v, rows %+v; want created counted and the counts refreshing", e.EpicRow, rows)
	}
	// The read runs apart from the page, which may answer before it begins.
	if !eventually(func() bool { return ct.lists.Load() == 1 }) {
		t.Errorf("%d reads started; want one while it runs", ct.lists.Load())
	}

	f.move(t, "SHOP-1", "Done")
	release()
	if !eventually(func() bool { e = f.epic(t); return !e.CountsRefreshing }) {
		t.Fatal("the counts never arrived")
	}
	if e.Built != 1 || e.CountsAt == nil {
		t.Errorf("after the read %+v; want one built, read now", e.EpicRow)
	}
}

// A tracker that fails leaves the counts as last known, with when they
// were read and why they are not newer.
func TestATrackerFailureKeepsTheLastCounts(t *testing.T) {
	t.Parallel()
	f, ct, now := countedEpic(t, 3)
	f.move(t, "SHOP-2", "Done")
	first := f.epic(t)
	if first.Built != 1 || first.CountsAt == nil {
		t.Fatalf("epic = %+v; want one built", first.EpicRow)
	}
	read := *first.CountsAt

	ct.failWith(errors.New("tracker down"))
	f.move(t, "SHOP-3", "Done")
	*now = now.Add(time.Minute)
	e, err := f.b.RefreshEpic(context.Background(), shopEpic)
	if err != nil {
		t.Fatal(err)
	}
	if e.Built != 1 || e.CountsAt == nil || !e.CountsAt.Equal(read) || !strings.Contains(e.CountsError, "tracker down") {
		t.Errorf("after a failed read %+v; want one built as read at %v, saying why", e.EpicRow, read)
	}
}
