package link

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"
)

// PingPath is the conductor's link route a worker pings to time a route.
const PingPath = "/link/ping"

// DialerOptions tune a Dialer. Timeout bounds a dial with its handshake,
// and a ping (default five seconds); Every is how often Watch pings the
// route in use (default ten seconds); OnChoose is told each route chosen.
type DialerOptions struct {
	Timeout  time.Duration
	Every    time.Duration
	OnChoose func(Choice)
}

// Dialer is a worker's way to its conductor: every connection encrypted,
// both ends checked, over the fastest of the conductor's addresses that
// works, moving to another when it fails.
type Dialer struct {
	id   *Identity
	want string
	opts DialerOptions

	// ping times one route for Pick; nil is Ping. A test sets it to give
	// routes round trips of its choosing, which scheduling on a loaded
	// machine cannot reorder.
	ping func(ctx context.Context, addr string) (time.Duration, error)

	mu    sync.Mutex
	addrs []string
	cur   Choice
	conns map[*routeConn]struct{}
}

// NewDialer is a dialer to the conductor whose key has fingerprint, at
// addrs.
func NewDialer(id *Identity, fingerprint string, addrs []string, opts DialerOptions) *Dialer {
	if opts.Timeout <= 0 {
		opts.Timeout = 5 * time.Second
	}
	if opts.Every <= 0 {
		opts.Every = 10 * time.Second
	}
	return &Dialer{id: id, want: fingerprint, opts: opts, addrs: slices.Clone(addrs), conns: map[*routeConn]struct{}{}}
}

// Addresses are the conductor's addresses the dialer tries.
func (d *Dialer) Addresses() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.addrs)
}

// SetAddresses replaces the conductor's addresses, as it reports them or
// as they are found again; the route in use stays until it fails.
func (d *Dialer) SetAddresses(addrs []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.addrs = slices.Clone(addrs)
}

// Current is the route in use, empty before one is chosen.
func (d *Dialer) Current() Choice {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cur
}

// Pick pings every address at once and uses the fastest that answers.
func (d *Dialer) Pick(ctx context.Context) (Choice, error) {
	addrs := d.Addresses()
	results := make([]probed, len(addrs))
	ping := d.ping
	if ping == nil {
		ping = d.Ping
	}
	var wg sync.WaitGroup
	for i, a := range addrs {
		wg.Go(func() {
			rt, err := ping(ctx, a)
			results[i] = probed{route: Route{Addr: a, Kind: Classify(a), RoundTrip: rt}, err: err}
		})
	}
	wg.Wait()
	c, err := choose(results, d.opts.Timeout)
	if err != nil {
		return Choice{}, err
	}
	d.mu.Lock()
	d.cur = c
	d.mu.Unlock()
	if d.opts.OnChoose != nil {
		d.opts.OnChoose(c)
	}
	return c, nil
}

// Ping times one ping of the conductor at addr: a fresh connection, its
// handshake checked both ways, and one request answered.
func (d *Dialer) Ping(ctx context.Context, addr string) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, d.opts.Timeout)
	defer cancel()
	start := time.Now()
	c, err := d.handshake(ctx, addr)
	if err != nil {
		return 0, err
	}
	defer func() { _ = c.Close() }()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	if _, err := fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: conductor\r\nConnection: close\r\n\r\n", PingPath); err != nil {
		return 0, fmt.Errorf("ping %s: %w", addr, err)
	}
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		return 0, fmt.Errorf("ping %s: %w", addr, err)
	}
	_ = res.Body.Close()
	if res.StatusCode/100 != 2 {
		return 0, fmt.Errorf("ping %s: %s", addr, res.Status)
	}
	return time.Since(start), nil
}

func (d *Dialer) handshake(ctx context.Context, addr string) (*tls.Conn, error) {
	td := tls.Dialer{NetDialer: &net.Dialer{Timeout: d.opts.Timeout}, Config: d.id.ClientTLS(d.want)}
	c, err := td.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", addr, err)
	}
	return c.(*tls.Conn), nil
}

// dial connects over the route in use, picking again when it fails.
func (d *Dialer) dial(ctx context.Context) (net.Conn, error) {
	if cur := d.Current(); cur.Route.Addr != "" {
		if c, err := d.dialRoute(ctx, cur.Route.Addr); err == nil {
			return c, nil
		}
	}
	c, err := d.Pick(ctx)
	if err != nil {
		return nil, err
	}
	return d.dialRoute(ctx, c.Route.Addr)
}

func (d *Dialer) dialRoute(ctx context.Context, addr string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, d.opts.Timeout)
	defer cancel()
	c, err := d.handshake(ctx, addr)
	if err != nil {
		return nil, err
	}
	rc := &routeConn{Conn: c, addr: addr, d: d}
	d.mu.Lock()
	d.conns[rc] = struct{}{}
	d.mu.Unlock()
	return rc, nil
}

// Watch pings the route in use every so often until ctx ends. When it
// stops answering, the dialer picks again and closes the connections on
// the failed route, so requests waiting on them fail over (HTTPClient
// sends them again) instead of hanging.
func (d *Dialer) Watch(ctx context.Context) {
	t := time.NewTicker(d.opts.Every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.check(ctx)
		}
	}
}

func (d *Dialer) check(ctx context.Context) {
	cur := d.Current()
	if cur.Route.Addr == "" {
		_, _ = d.Pick(ctx)
		return
	}
	if _, err := d.Ping(ctx, cur.Route.Addr); err == nil || ctx.Err() != nil {
		return
	}
	next, err := d.Pick(ctx)
	if err == nil && next.Route.Addr == cur.Route.Addr {
		return
	}
	d.closeRoute(cur.Route.Addr)
}

// closeRoute closes every open connection over addr.
func (d *Dialer) closeRoute(addr string) {
	d.mu.Lock()
	var stale []*routeConn
	for c := range d.conns {
		if c.addr == addr {
			stale = append(stale, c)
		}
	}
	d.mu.Unlock()
	for _, c := range stale {
		_ = c.Close()
	}
}

// routeConn is a connection the dialer keeps track of by route.
type routeConn struct {
	net.Conn
	addr string
	d    *Dialer
	once sync.Once
}

func (c *routeConn) Close() error {
	c.once.Do(func() {
		c.d.mu.Lock()
		delete(c.d.conns, c)
		c.d.mu.Unlock()
	})
	return c.Conn.Close() //nolint:wrapcheck // a connection's own close
}

// HTTPClient is an HTTP client to the conductor over the dialer: any
// https URL reaches the conductor over the route in use, whatever its
// host. A request its sender marks safe to send again (ResendKey) whose
// connection fails is sent again, over another route when the first
// failed, up to three times; any other is not.
func (d *Dialer) HTTPClient() *http.Client {
	t := &http.Transport{
		DialTLSContext:  func(ctx context.Context, _, _ string) (net.Conn, error) { return d.dial(ctx) },
		IdleConnTimeout: 90 * time.Second,
	}
	return &http.Client{Transport: Resending(t)}
}

// ResendKey is the header a sender sets on a request the conductor may be
// sent twice to no effect, naming it.
const ResendKey = "Idempotency-Key"

// Resending is next sending a request again when its connection fails.
func Resending(next http.RoundTripper) http.RoundTripper {
	return &retrying{next: next}
}

// retrying sends a request again when its connection fails.
type retrying struct {
	next http.RoundTripper
}

const sendTries = 3

func (r *retrying) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := r.next.RoundTrip(req)
	for try := 1; err != nil && try < sendTries && replayable(req); try++ {
		if req.Context().Err() != nil {
			break
		}
		again := req.Clone(req.Context())
		if req.GetBody != nil {
			body, berr := req.GetBody()
			if berr != nil {
				return nil, fmt.Errorf("send again: %w", berr)
			}
			again.Body = body
		}
		res, err = r.next.RoundTrip(again)
	}
	return res, err //nolint:wrapcheck // the transport's own error, as a client expects
}

// replayable says whether req may be sent again: its sender marked it safe
// to send twice (ResendKey), and its body can be read again. Unmarked, a
// request whose answer was lost is not sent again, as the first may have
// taken effect: a work request sent twice lost the grant the first was
// given.
func replayable(req *http.Request) bool {
	if req.Header.Get(ResendKey) == "" {
		return false
	}
	return req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
}
