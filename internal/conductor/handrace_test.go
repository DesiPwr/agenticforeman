package conductor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// A lease taken back after Hand grants it but before its build starts
// waiting, as pausing or removing the machine can do at that moment, ends
// the build at once rather than at the next poll: nothing waited on the
// lease yet to be told.
func TestALeaseTakenBackBeforeTheBuildWaitsEndsItAtOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1))
	f.desk.cfg.Poll = time.Hour
	m, err := f.st.MachineByName(ctx, "ann")
	if err != nil {
		t.Fatal(err)
	}
	l, err := f.st.GrantMachineLease(ctx, store.MachineLease{RunID: f.run.ID, Ticket: "DEV-7", MachineID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.desk.Revoke(ctx, l.ID, "ann was removed"); err != nil {
		t.Fatal(err)
	}
	out := make(chan error, 1)
	go func() {
		_, err := f.desk.handOver(ctx, "ann", workerproto.WorkGrant{Run: f.run.ID, Lease: l.ID, Ticket: workerproto.Ticket{Key: "DEV-7"}})
		out <- err
	}()
	select {
	case err := <-out:
		if !errors.Is(err, ErrLeaseRevoked) {
			t.Fatalf("hand = %v; want taken back", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a build whose lease was taken back before it waited did not end at once")
	}
}
