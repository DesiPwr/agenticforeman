package app

import (
	"testing"
	"time"
)

// waitLimit is how long eventually waits before giving up. It only bounds a
// test that is already failing: these tests run in parallel under the race
// detector, where a correct wait of a few seconds is routine, so a limit
// near that fails good code.
const waitLimit = time.Minute

// eventually checks ok until it holds, and reports whether it did within
// waitLimit.
func eventually(ok func() bool) bool {
	limit := time.NewTimer(waitLimit)
	defer limit.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for !ok() {
		select {
		case <-limit.C:
			return ok()
		case <-tick.C:
		}
	}
	return true
}

// waitUntil fails the test, saying what it waited for, unless ok comes to
// hold.
func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	if !eventually(ok) {
		t.Fatalf("waited %v for %s", waitLimit, what)
	}
}

func TestEventually(t *testing.T) {
	t.Parallel()
	n := 0
	if !eventually(func() bool { n++; return n == 3 }) || n != 3 {
		t.Errorf("eventually stopped after %d checks; want true on the third", n)
	}
}
