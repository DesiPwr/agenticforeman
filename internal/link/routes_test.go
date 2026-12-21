package link

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/linktest"
)

func TestClassifyNamesTheKindOfEachRoute(t *testing.T) {
	tests := []struct {
		addr string
		want Kind
	}{
		{"127.0.0.1:7443", KindThisMachine},
		{"[::1]:7443", KindThisMachine},
		{"192.168.1.20:7443", KindLocal},
		{"10.0.0.4:7443", KindLocal},
		{"172.16.3.1:7443", KindLocal},
		{"[fe80::1]:7443", KindLocal},
		{"100.101.102.103:7443", KindVPN},
		{"mac.tail1234.ts.net:7443", KindVPN},
		{"8.8.8.8:7443", KindOther},
		{"conductor.example.com:7443", KindOther},
		{"not an address", KindOther},
	}
	for _, tt := range tests {
		if got := Classify(tt.addr); got != tt.want {
			t.Errorf("Classify(%q) = %q, want %q", tt.addr, got, tt.want)
		}
	}
}

// pingServer is a conductor's link that answers pings and counts the
// messages each ticket sends, over TLS checked both ways.
type pingServer struct {
	addr string
	mu   sync.Mutex
	got  map[string]int
}

func startPingServer(t *testing.T, conductor *Identity, allow func(string) error) *pingServer {
	t.Helper()
	ps := &pingServer{got: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+PingPath, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("POST /message", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		ps.mu.Lock()
		ps.got[string(b)]++
		ps.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	ln, err := tls.Listen("tcp", "127.0.0.1:0", conductor.ServerTLS(allow))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	ps.addr = ln.Addr().String()
	return ps
}

func (ps *pingServer) count(msg string) int {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.got[msg]
}

func allowAll(string) error { return nil }

func startProxy(t *testing.T, target string) *linktest.Proxy {
	t.Helper()
	p, err := linktest.Start(context.Background(), target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func TestPickChoosesTheFastestRouteThatWorks(t *testing.T) {
	conductor, worker := newIdentity(t), newIdentity(t)
	srv := startPingServer(t, conductor, allowAll)
	slow, fast, dead := startProxy(t, srv.addr), startProxy(t, srv.addr), startProxy(t, srv.addr)
	dead.Partition()
	// Each route is pinged for real, so only one that works can be picked,
	// but the round trips compared are the test's: measured ones on a
	// loaded CI runner were reordered by scheduling, however far apart a
	// proxy's delay set them. The limit is a backstop for the working
	// routes, far above any real ping.
	d := NewDialer(worker, conductor.Fingerprint(), []string{dead.Addr(), slow.Addr(), fast.Addr()}, DialerOptions{Timeout: time.Minute})
	took := map[string]time.Duration{fast.Addr(): 2 * time.Millisecond, slow.Addr(): 60 * time.Millisecond}
	d.ping = func(ctx context.Context, addr string) (time.Duration, error) {
		if addr == dead.Addr() {
			// The partition passes nothing, so the dead route never
			// answers however short the wait: no need to sit out the limit.
			short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
			ctx = short
		}
		if _, err := d.Ping(ctx, addr); err != nil {
			return 0, err
		}
		return took[addr], nil
	}
	got, err := d.Pick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Route.Addr != fast.Addr() {
		t.Fatalf("picked %s (%s), want the fast route %s", got.Route.Addr, got.Why, fast.Addr())
	}
	for _, want := range []string{fast.Addr(), "fastest", slow.Addr(), dead.Addr(), "did not answer"} {
		if !strings.Contains(got.Why, want) {
			t.Errorf("why %q does not name %q", got.Why, want)
		}
	}
	if d.Current().Route.Addr != fast.Addr() {
		t.Errorf("current route %s, want %s", d.Current().Route.Addr, fast.Addr())
	}
}

func TestPickFailsWhenNoRouteWorks(t *testing.T) {
	conductor, worker, impostor := newIdentity(t), newIdentity(t), newIdentity(t)
	fake := startPingServer(t, impostor, allowAll)
	d := NewDialer(worker, conductor.Fingerprint(), []string{fake.addr, "127.0.0.1:1"}, DialerOptions{Timeout: 300 * time.Millisecond})
	_, err := d.Pick(context.Background())
	if !errors.Is(err, ErrNoRoute) {
		t.Fatalf("err %v, want ErrNoRoute", err)
	}
	if !strings.Contains(err.Error(), "not the conductor") {
		t.Errorf("err %q does not say the impostor is not the conductor", err)
	}
}

func TestARefusedKeyIsNotARouteThatWorks(t *testing.T) {
	conductor, worker := newIdentity(t), newIdentity(t)
	srv := startPingServer(t, conductor, func(string) error { return errors.New("not approved") })
	d := NewDialer(worker, conductor.Fingerprint(), []string{srv.addr}, DialerOptions{Timeout: 300 * time.Millisecond})
	if _, err := d.Pick(context.Background()); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("a refused key gave a route: %v", err)
	}
}

// sendTicket sends n messages for ticket through c, one after another, as
// a ticket's events go, failing on the first that does not arrive.
func sendTicket(ctx context.Context, c *http.Client, ticket string, n int, between func(i int)) error {
	for i := range n {
		between(i)
		msg := fmt.Sprintf("%s-%d", ticket, i)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://conductor/message", bytes.NewBufferString(msg))
		if err != nil {
			return fmt.Errorf("message %d: %w", i, err)
		}
		req.Header.Set(ResendKey, msg) // the conductor takes a message sent twice as once
		res, err := c.Do(req)
		if err != nil {
			return fmt.Errorf("message %d: %w", i, err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusNoContent {
			return fmt.Errorf("message %d: %s", i, res.Status)
		}
	}
	return nil
}

func TestABlockedRouteFallsBackMidTicketWithoutFailingIt(t *testing.T) {
	conductor, worker := newIdentity(t), newIdentity(t)
	srv := startPingServer(t, conductor, allowAll)
	fast, slow := startProxy(t, srv.addr), startProxy(t, srv.addr)
	slow.SetDelay(40 * time.Millisecond)
	var chosen []Choice
	var mu sync.Mutex
	d := NewDialer(worker, conductor.Fingerprint(), []string{slow.Addr(), fast.Addr()}, DialerOptions{
		Timeout: 400 * time.Millisecond, Every: 50 * time.Millisecond,
		OnChoose: func(c Choice) { mu.Lock(); chosen = append(chosen, c); mu.Unlock() },
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := d.Pick(ctx); err != nil {
		t.Fatal(err)
	}
	go d.Watch(ctx)
	c := d.HTTPClient()
	err := sendTicket(ctx, c, "DEV-1", 10, func(i int) {
		if i == 4 {
			fast.Partition() // the fast route stops passing anything mid-ticket
		}
	})
	if err != nil {
		t.Fatalf("the ticket failed when its route was blocked: %v", err)
	}
	for i := range 10 {
		if n := srv.count(fmt.Sprintf("DEV-1-%d", i)); n < 1 {
			t.Errorf("message %d never arrived", i)
		}
	}
	if got := d.Current().Route.Addr; got != slow.Addr() {
		t.Errorf("after the block the route is %s, want the other route %s", got, slow.Addr())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(chosen) < 2 || chosen[0].Route.Addr != fast.Addr() || chosen[len(chosen)-1].Route.Addr != slow.Addr() {
		t.Fatalf("routes chosen %+v, want the fast one then the other", chosen)
	}
	if why := chosen[len(chosen)-1].Why; !strings.Contains(why, fast.Addr()) || !strings.Contains(why, "did not answer") {
		t.Errorf("the fallback's why %q does not say the fast route stopped answering", why)
	}
}

func TestADroppedConnectionRedialsTheSameRoute(t *testing.T) {
	conductor, worker := newIdentity(t), newIdentity(t)
	srv := startPingServer(t, conductor, allowAll)
	p := startProxy(t, srv.addr)
	d := NewDialer(worker, conductor.Fingerprint(), []string{p.Addr()}, DialerOptions{Timeout: 400 * time.Millisecond})
	ctx := context.Background()
	if _, err := d.Pick(ctx); err != nil {
		t.Fatal(err)
	}
	err := sendTicket(ctx, d.HTTPClient(), "DEV-2", 4, func(i int) {
		if i == 2 {
			p.Drop()
		}
	})
	if err != nil {
		t.Fatalf("a dropped connection failed the ticket: %v", err)
	}
}
