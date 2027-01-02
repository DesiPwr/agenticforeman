package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testGiB = int64(1) << 30

// peakStore is a store whose clock the test moves, with the steps that
// record and read acme/pipes's stack peaks.
type peakStore struct {
	*Store
	t     *testing.T
	clock time.Time
}

func newPeakStore(t *testing.T) *peakStore {
	t.Helper()
	s, _ := openTest(t)
	p := &peakStore{Store: s, t: t, clock: fixedNow}
	s.now = func() time.Time { return p.clock }
	return p
}

func (p *peakStore) record(stack string, bytes int64) {
	p.t.Helper()
	if err := p.RecordStackPeak(context.Background(), "acme/pipes", stack, bytes); err != nil {
		p.t.Fatal(err)
	}
}

// stacks records n usual stacks, 6 GiB each, an hour apart.
func (p *peakStore) stacks(n int) {
	p.t.Helper()
	for i := range n {
		p.clock = p.clock.Add(time.Hour)
		p.record(fmt.Sprintf("usual-%d", i), 6*testGiB)
	}
}

func (p *peakStore) want(when string, bytes int64) {
	p.t.Helper()
	got, err := p.StackPeak(context.Background(), "ACME/Pipes")
	if err != nil || got != bytes {
		p.t.Errorf("%s: StackPeak = %d, %v; want %d, whatever the repo's case", when, got, err, bytes)
	}
}

// The largest recent stack is planned for: a later, smaller one (a try cut
// short, a quiet ticket) does not lower it.
func TestStackPeakKeepsTheLargestRecentStack(t *testing.T) {
	t.Parallel()
	p := newPeakStore(t)
	ctx := context.Background()
	if _, err := p.StackPeak(ctx, "acme/pipes"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no peak yet: err = %v, want ErrNotFound", err)
	}
	p.record("one", 5*testGiB)
	p.record("one", 3*testGiB)
	p.want("one stack, read lower later", 5*testGiB)
	p.record("two", 6*testGiB)
	p.want("a larger stack", 6*testGiB)
	p.record("three", 2*testGiB)
	p.want("a smaller stack", 6*testGiB)
	for _, ids := range [][2]string{{"", "one"}, {"acme/pipes", ""}} {
		if err := p.RecordStackPeak(ctx, ids[0], ids[1], 1); err == nil {
			t.Errorf("a peak with repo %q and stack %q was kept", ids[0], ids[1])
		}
	}
}

func TestStackPeakForgetsAnUnusualStack(t *testing.T) {
	t.Parallel()
	p := newPeakStore(t)
	p.record("unusual", 25*testGiB)
	p.stacks(stacksPlanned)
	p.want("before the newer stacks settle", 25*testGiB)
	p.clock = p.clock.Add(stackSettles)
	p.want("after as many newer stacks as are planned for", 6*testGiB)
	p.record("heavy", 9*testGiB)
	p.want("a new higher peak", 9*testGiB)
}

func TestStackPeakHoldsUntilEnoughNewerStacks(t *testing.T) {
	t.Parallel()
	p := newPeakStore(t)
	p.record("large", 25*testGiB)
	p.stacks(stacksPlanned - 1)
	p.clock = p.clock.Add(stackSettles)
	p.want("one newer stack too few", 25*testGiB)
}

// Stacks just started read far under their peak, however many there are.
func TestStackPeakIsNotLoweredByStacksJustStarted(t *testing.T) {
	t.Parallel()
	p := newPeakStore(t)
	p.stacks(stacksPlanned)
	p.clock = p.clock.Add(48 * time.Hour)
	for i := range 3 * stacksPlanned {
		p.record(fmt.Sprintf("new-%d", i), testGiB/4)
	}
	p.want("many stacks just started", 6*testGiB)
	for i := range 3 * stacksPlanned {
		p.record(fmt.Sprintf("new-%d", i), 5*testGiB)
	}
	p.clock = p.clock.Add(stackSettles)
	p.want("once they have shown their peaks", 5*testGiB)
}

func TestStackPeakHoldsWithNothingMeasuredLately(t *testing.T) {
	t.Parallel()
	p := newPeakStore(t)
	p.record("one", 6*testGiB)
	p.clock = p.clock.Add(90 * 24 * time.Hour)
	p.want("months later", 6*testGiB)
}

// A store from before each stack had its own peak forgets its one figure,
// the largest ever, and plans for the first stack measured after.
func TestStackPeakFromAnOlderStoreIsForgotten(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	const before = 83
	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		strings.Join(migrations[:before], ";\n"),
		fmt.Sprintf("PRAGMA user_version = %d", before),
		fmt.Sprintf(`INSERT INTO stack_peaks VALUES ('acme/pipes', %d, '%s')`, 25*testGiB, fixedNow.Add(-48*time.Hour).Format(timeLayout)),
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	p := &peakStore{Store: s, t: t, clock: fixedNow}
	s.now = func() time.Time { return p.clock }
	if n, err := s.StackPeak(ctx, "acme/pipes"); !errors.Is(err, ErrNotFound) {
		t.Errorf("just upgraded: peak %d, %v; want none measured", n, err)
	}
	p.record("one", 6*testGiB)
	p.want("after one stack", 6*testGiB)
}
