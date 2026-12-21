package app

import (
	"context"
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// baseHost is stubHost with pull request 2 on main, whose tip t1 it holds.
type baseHost struct{ *stubHost }

func (baseHost) BranchHead(context.Context, string) (string, error) { return "t1", nil }

// builtWithoutRun is mergeRun's run with DEV-1 building, no pull request
// yet, and DEV-2 recorded as joining after it started, as a joiner can
// join a run while another ticket builds.
func builtWithoutRun(t *testing.T, joins bool) (*store.Store, store.Run) {
	t.Helper()
	ctx := context.Background()
	st := mergeRun(t)
	r, err := st.LatestRun(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-1", State: "building"}); err != nil {
		t.Fatal(err)
	}
	if joins {
		if _, err := st.AppendEvent(ctx, store.Event{RunID: r.ID, Kind: scheduler.EventTicketJoined, Subject: "DEV-2", Body: "joined the run"}); err != nil {
			t.Fatal(err)
		}
	}
	return st, r
}

// mergeDEV2 merges DEV-2 of builtWithoutRun's run, its pull request on main.
func mergeDEV2(t *testing.T, joins bool) (merge.Result, error) {
	t.Helper()
	st, r := builtWithoutRun(t, joins)
	h := openPulls()
	p := h.pulls[2]
	p.BaseRef = "main"
	h.pulls[2] = p
	return mergeTicket(context.Background(), st, baseHost{h}, outsideProducers{}, r, "DEV-2", "squash", "", 0, false, nil)
}

func TestAfmMergeDoesNotHoldAJoinerForAProducerItWasBuiltWithout(t *testing.T) {
	t.Parallel()
	res, err := mergeDEV2(t, true)
	if err != nil {
		t.Fatalf("joined after DEV-1 started: %v; it was built without DEV-1", err)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Producer != "DEV-1" {
		t.Errorf("Skipped = %+v, want DEV-1 named", res.Skipped)
	}
	if got := skippedLines(res.Skipped); len(got) != 1 || got[0] != "merged without waiting for "+res.Skipped[0].String() {
		t.Errorf("skippedLines = %q", got)
	}
	if skippedLines(nil) != nil {
		t.Error("skippedLines(nil) is not nil: a merge that skipped nothing must read as before")
	}
}

func TestAfmMergeHoldsATicketPlannedWithItsProducer(t *testing.T) {
	t.Parallel()
	_, err := mergeDEV2(t, false)
	var wait *merge.OrderWait
	if !errors.As(err, &wait) || wait.Producer != "DEV-1" {
		t.Errorf("planned with its producer: err = %v, want it to wait for DEV-1", err)
	}
}

var _ merge.Host = baseHost{}
