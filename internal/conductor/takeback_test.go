package conductor

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// logBuffer is a log the desk writes from several goroutines.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p) //nolint:wrapcheck // a test's buffer
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// queuedLease waits for a grant to be queued for ann and returns its lease.
func queuedLease(t *testing.T, f fixture) string {
	t.Helper()
	var lease string
	waitUntil(t, func() bool {
		f.desk.mu.Lock()
		defer f.desk.mu.Unlock()
		if q := f.desk.queue["ann"]; len(q) > 0 {
			lease = q[0].grant.Lease
		}
		return lease != ""
	})
	return lease
}

// the desk's hand-off is logged, so serve.log shows each grant's
// way to its worker: queued for it, then taken when it asks.
func TestTheDesksHandOffIsLogged(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1))
	var logged logBuffer
	f.desk.cfg.Log = slog.New(slog.NewTextHandler(&logged, nil))
	done := f.build("ann")
	lease := queuedLease(t, f)
	if s := logged.String(); !strings.Contains(s, "a ticket is handed to a worker") || !strings.Contains(s, "lease="+lease) ||
		!strings.Contains(s, "ticket=DEV-7") {
		t.Errorf("log %q does not say DEV-7 was handed to ann under its lease", s)
	}
	ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	if s := logged.String(); !strings.Contains(s, "a worker takes its grant") {
		t.Errorf("log %q does not say ann took its grant", s)
	}
	if err := f.desk.Revoke(context.Background(), lease, "the test ends"); err != nil {
		t.Fatal(err)
	}
	wait(t, done)
}

// a grant still waiting for its worker to ask is not yet taken,
// so no check-in can name it; once the worker asks it is.
func TestTakenAtSaysWhetherTheWorkerTookTheGrant(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1))
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	f.desk.cfg.Now = func() time.Time { return now }
	done := f.build("ann")
	lease := queuedLease(t, f)
	if !f.desk.Knows(lease) {
		t.Error("the desk does not know the grant it queued")
	}
	if _, taken := f.desk.TakenAt(lease); taken {
		t.Error("a queued grant reads as taken")
	}
	ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	if at, taken := f.desk.TakenAt(lease); !taken || !at.Equal(now) {
		t.Errorf("TakenAt = %v, %v; want %v, taken", at, taken, now)
	}
	if f.desk.Knows("no-such-lease") {
		t.Error("the desk knows a lease it never granted")
	}
	if err := f.desk.Revoke(context.Background(), lease, "the test ends"); err != nil {
		t.Fatal(err)
	}
	wait(t, done)
}

// a grant taken back before its worker asked for it says the
// worker never took it, not that the conductor cannot tell, and the build
// ends taken back, for the scheduler to place the ticket again.
func TestAGrantTakenBackBeforeItsWorkerAskedSaysItNeverTookIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1))
	done := f.build("ann")
	lease := queuedLease(t, f)
	if err := f.desk.Revoke(context.Background(), lease, "ann checks in without it"); err != nil {
		t.Fatal(err)
	}
	b := wait(t, done)
	if !errors.Is(b.err, scheduler.ErrTakenBack) || !strings.Contains(b.err.Error(), "the worker never took it") {
		t.Errorf("Build err = %v; want taken back, saying the worker never took it", b.err)
	}
	l, err := f.st.GetMachineLease(context.Background(), lease)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(l.RevokedWhy, "the worker never took it") || strings.Contains(l.RevokedWhy, "cannot tell") {
		t.Errorf("the record's why %q; want it to say the worker never took it", l.RevokedWhy)
	}
}

// a take-back says how far the worker got: it took the grant but
// never named it in a check-in, or it had started the build.
func TestATakeBackSaysHowFarTheWorkerGot(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		acknowledge bool
		want        string
	}{
		"taken":   {false, "the worker never started the build"},
		"started": {true, "the worker had started the build"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, online("ann", 1))
			done := f.build("ann")
			g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
			if tt.acknowledge {
				f.desk.Acknowledge(g.Lease)
			}
			if err := f.desk.Revoke(context.Background(), g.Lease, "ann went away"); err != nil {
				t.Fatal(err)
			}
			if b := wait(t, done); !errors.Is(b.err, scheduler.ErrTakenBack) || !strings.Contains(b.err.Error(), tt.want) {
				t.Errorf("Build err = %v; want taken back, saying %q", b.err, tt.want)
			}
		})
	}
}

// A grant its worker took but
// never named in a check-in goes back to the front of its queue once, so
// the worker gets it on its next ask; one acknowledged, or put back
// before, is for the watch to take back instead.
func TestAGrantItsWorkerNeverAcknowledgedGoesBackInTheQueueOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1))
	done := f.build("ann")
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	if !f.desk.Requeue("ann", g.Lease) {
		t.Fatal("a grant its worker never acknowledged was not put back")
	}
	if _, taken := f.desk.TakenAt(g.Lease); taken {
		t.Error("a grant put back reads as taken")
	}
	again := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	if again.Lease != g.Lease {
		t.Fatalf("next ask got lease %s; want the requeued %s", again.Lease, g.Lease)
	}
	if f.desk.Requeue("ann", g.Lease) {
		t.Error("a grant was put back twice")
	}
	if f.desk.Requeue("ann", "no-such-lease") {
		t.Error("a lease the desk does not hold was put back")
	}
	if err := f.desk.Revoke(context.Background(), g.Lease, "the test ends"); err != nil {
		t.Fatal(err)
	}
	wait(t, done)
}

// An acknowledged grant is never put back: its worker started the build.
func TestAnAcknowledgedGrantIsNotPutBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1))
	done := f.build("ann")
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	f.desk.Acknowledge(g.Lease)
	if f.desk.Requeue("ann", g.Lease) {
		t.Error("an acknowledged grant was put back")
	}
	if err := f.desk.Revoke(context.Background(), g.Lease, "the test ends"); err != nil {
		t.Fatal(err)
	}
	wait(t, done)
}

// A grant whose lease was taken back in the record while it waited is
// never handed out, even before the build waiting on it has looked.
func TestAGrantTakenBackInTheRecordIsNotHandedOut(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1))
	f.desk.cfg.Poll = time.Hour // the build does not look again in this test
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _, _ = f.rw.Build(ctx, "ann", ticket) }()
	lease := queuedLease(t, f)
	if err := f.st.RevokeMachineLease(context.Background(), lease, "machine ann was removed"); err != nil {
		t.Fatal(err)
	}
	if g, err := f.desk.Work(context.Background(), "ann", &workerproto.WorkRequest{Machine: "ann", Slots: 1}); g != nil || err != nil {
		t.Errorf("Work = %+v, %v; want no grant for a lease taken back", g, err)
	}
}
