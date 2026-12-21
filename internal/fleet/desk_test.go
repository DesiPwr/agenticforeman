package fleet

import (
	"context"
	"testing"
	"time"

	// The server's one desk of worker builds, which the watch
	// takes leases back through; this package's tests name a fake
	// conductor of their own.
	cdesk "github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// newDesk is the conductor's desk over st on the test's clock, looking at
// its leases often.
func newDesk(st *store.Store, now func() time.Time) *cdesk.Desk {
	return cdesk.New(st, cdesk.Config{Now: now, Poll: 10 * time.Millisecond})
}

// deskOutcome is how a hand ended.
type deskOutcome struct {
	res workerproto.Result
	err error
}

// handed runs Hand to ann-mbp in the background and gives its outcome.
func handed(ctx context.Context, d *cdesk.Desk, g workerproto.WorkGrant) <-chan deskOutcome {
	ch := make(chan deskOutcome, 1)
	go func() {
		res, err := d.Hand(ctx, "ann-mbp", g)
		ch <- deskOutcome{res: res, err: err}
	}()
	return ch
}

// work waits for ann-mbp's next grant.
func work(t *testing.T, d *cdesk.Desk) *workerproto.WorkGrant {
	t.Helper()
	const machine = "ann-mbp"
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		g, err := d.Work(context.Background(), machine, &workerproto.WorkRequest{Machine: machine, Slots: 1})
		if err != nil {
			t.Fatal(err)
		}
		if g != nil {
			return g
		}
	}
	t.Fatalf("%s got no work", machine)
	return nil
}

func grant() workerproto.WorkGrant {
	return workerproto.WorkGrant{Run: 1, Ticket: workerproto.Ticket{Key: "DEV-1", Title: "Show the widgets"},
		Plan: workerproto.PlanPart{Repo: "o/api", Base: "main", Branch: "dev-1-show-the-widgets"}}
}

// queuedLease waits for DEV-1's grant to wait at the desk for its worker
// to ask, and gives its lease.
func queuedLease(t *testing.T, st *store.Store, d *cdesk.Desk) string {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		l, err := st.LiveMachineLease(context.Background(), "DEV-1")
		if err != nil || !d.Knows(l.ID) {
			continue
		}
		if _, taken := d.TakenAt(l.ID); !taken {
			return l.ID
		}
	}
	t.Fatal("the hand queued no grant")
	return ""
}
