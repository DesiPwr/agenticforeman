package fleet

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cdesk "github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// losingDesk serves d's work route, and cuts the connection of the first
// work request after the desk answered it, as a link that drops while the
// grant is on its way does.
func losingDesk(t *testing.T, d *cdesk.Desk) *httptest.Server {
	t.Helper()
	var asks atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read: %v", err)
			return
		}
		m, err := workerproto.Decode(raw)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req := m.(*workerproto.WorkRequest)
		g, err := d.Work(r.Context(), req.Machine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if asks.Add(1) == 1 {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		if g == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		out, err := workerproto.Encode(g)
		if err != nil {
			t.Errorf("encode: %v", err)
			return
		}
		_, _ = w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The desk marked a grant taken as it answered, the
// link dropped before the answer arrived, and the link's resend found
// nothing, so the worker never built the ticket and the conductor took it
// back 18s later. The resend now carries the same request id and gets the
// same grant.
func TestAWorkAnswerLostAfterItWasTakenIsGivenAgainToTheResend(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r.checkIn()
	d := newDesk(r.st, r.clock.Now)
	g := grant()
	g.Run = r.run
	_ = handed(ctx, d, g)
	lease := queuedLease(t, r.st, d)
	srv := losingDesk(t, d)
	c := &Client{Base: srv.URL, HTTP: &http.Client{Transport: link.Resending(&http.Transport{})}, Machine: "ann-mbp"}
	got, err := c.Work(ctx, workerproto.WorkRequest{Machine: "ann-mbp", Slots: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Lease != lease {
		t.Fatalf("the resend got %+v; want the grant of lease %s", got, lease)
	}
}

// A request id the desk answered with a grant gets that grant again until
// the worker holds it; another id does not get it, and once held the old
// id gets nothing more.
func TestARepeatedWorkRequestGetsTheGrantItWasGivenUntilItIsHeld(t *testing.T) {
	t.Parallel()
	r, d, w := unreportedRig(t)
	ctx := context.Background()
	g := grant()
	g.Run = r.run
	_ = handed(ctx, d, g)
	lease := queuedLease(t, r.st, d)
	ask := func(id string) *workerproto.WorkGrant {
		t.Helper()
		got, err := d.Work(ctx, "ann-mbp", &workerproto.WorkRequest{Machine: "ann-mbp", Slots: 1, Request: id})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := ask("r1"); got == nil || got.Lease != lease {
		t.Fatalf("first ask = %+v; want lease %s", got, lease)
	}
	if got := ask("r1"); got == nil || got.Lease != lease {
		t.Fatalf("repeated ask = %+v; want lease %s again", got, lease)
	}
	if got := ask("r2"); got != nil {
		t.Fatalf("another request got %+v; want nothing", got)
	}
	if _, err := w.CheckIn(ctx, heartbeat(r, lease)); err != nil {
		t.Fatal(err)
	}
	if got := ask("r1"); got != nil {
		t.Fatalf("a repeat after the lease is held got %+v; want nothing", got)
	}
}

// A grant the worker took but never named in a check-in goes back in the
// queue rather than being taken back: the worker gets it on its next ask.
// Lost a second time, it is taken back saying the worker never started
// it, so the ticket is placed again.
func TestAGrantItsWorkerNeverAcknowledgedGoesBackInTheQueue(t *testing.T) {
	t.Parallel()
	r, d, w := unreportedRig(t)
	ctx := context.Background()
	g := grant()
	g.Run = r.run
	out := handed(ctx, d, g)
	first := work(t, d)
	r.clock.Add(DefaultGrace + time.Second)
	if _, err := w.CheckIn(ctx, heartbeat(r)); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-out:
		t.Fatalf("an unacknowledged grant ended its hand: %v", o.err)
	default:
	}
	if l, _ := r.st.GetMachineLease(ctx, first.Lease); !l.RevokedAt.IsZero() {
		t.Fatalf("an unacknowledged grant was taken back: %s", l.RevokedWhy)
	}
	if n := r.history(HistoryTookBack); n != 0 {
		t.Errorf("work taken back entries = %d; want none", n)
	}
	again := work(t, d)
	if again.Lease != first.Lease {
		t.Fatalf("next ask got lease %s; want the requeued %s", again.Lease, first.Lease)
	}
	r.clock.Add(DefaultGrace + time.Second)
	if _, err := w.CheckIn(ctx, heartbeat(r)); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-out:
		if !errors.Is(o.err, cdesk.ErrLeaseRevoked) || !strings.Contains(o.err.Error(), "never started the build") {
			t.Fatalf("hand = %v; want taken back saying the worker never started the build", o.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a grant lost twice was never taken back")
	}
}

// A lease taken back says whether its worker had started the build.
func TestATakeBackSaysWhetherTheWorkerStartedTheBuild(t *testing.T) {
	t.Parallel()
	r, d, w := unreportedRig(t)
	ctx := context.Background()
	g := grant()
	g.Run = r.run
	out := handed(ctx, d, g)
	got := work(t, d)
	if err := d.Event(ctx, "ann-mbp", &workerproto.EventReport{Lease: got.Lease, Ticket: "DEV-1", Event: cdesk.EventStarted, Detail: "{}"}); err != nil {
		t.Fatal(err)
	}
	r.clock.Add(DefaultGrace + time.Second)
	if _, err := w.CheckIn(ctx, heartbeat(r)); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-out:
		if !errors.Is(o.err, cdesk.ErrLeaseRevoked) || !strings.Contains(o.err.Error(), "the worker had started the build") {
			t.Fatalf("hand = %v; want taken back saying the worker had started the build", o.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a started build its worker stopped reporting was never taken back")
	}
	if l, _ := r.st.GetMachineLease(ctx, got.Lease); !strings.Contains(l.RevokedWhy, "had started the build") {
		t.Errorf("the record's why %q does not say the build had started", l.RevokedWhy)
	}
}
