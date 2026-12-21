package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// Docker publishes a sandbox's ports on 127.0.0.1 only, but "localhost" often
// resolves to ::1 first (macOS does this), so a test dialling localhost:<port>
// would miss the stack. Each sandbox gets a forwarder namespace: for every
// published port, afm listens on the same port on [::1] and passes the
// connection to 127.0.0.1. The port is the one Docker chose for this
// sandbox, so sandboxes never share one.
type forwarders struct {
	mu  sync.Mutex
	set map[string][]net.Listener // by Compose project
}

// forward replaces the project's forwarders with one per endpoint. A machine
// with no IPv6 loopback has nothing to forward for. A port something else
// already holds on ::1 is logged and skipped: the stack still answers on
// 127.0.0.1, so it is no reason to fail the sandbox.
func (m *Manager) forward(ctx context.Context, project string, eps []Endpoint) error {
	m.unforward(project)
	if !hasIPv6(ctx) {
		return nil
	}
	var ls []net.Listener
	for _, ep := range eps {
		_, port, err := net.SplitHostPort(ep.Host)
		if err != nil {
			closeAll(ls)
			return fmt.Errorf("forward %s: %w", ep.Host, err)
		}
		var lc net.ListenConfig
		l, err := lc.Listen(ctx, "tcp6", net.JoinHostPort("::1", port))
		if err != nil {
			m.log.Warn("IPv6 forwarder skipped; the port answers on 127.0.0.1 only",
				"project", project, "service", ep.Service, "port", port, "err", err)
			continue
		}
		go serve(l, net.JoinHostPort("127.0.0.1", port))
		ls = append(ls, l)
	}
	m.fwd.mu.Lock()
	defer m.fwd.mu.Unlock()
	if m.fwd.set == nil {
		m.fwd.set = map[string][]net.Listener{}
	}
	m.fwd.set[project] = ls
	return nil
}

// unforward closes the project's forwarders.
func (m *Manager) unforward(project string) {
	m.fwd.mu.Lock()
	ls := m.fwd.set[project]
	delete(m.fwd.set, project)
	m.fwd.mu.Unlock()
	closeAll(ls)
}

// Close stops every forwarder. Stacks keep running; afm finds them again by
// project name.
func (m *Manager) Close() {
	m.fwd.mu.Lock()
	set := m.fwd.set
	m.fwd.set = nil
	m.fwd.mu.Unlock()
	for _, ls := range set {
		closeAll(ls)
	}
}

func closeAll(ls []net.Listener) {
	for _, l := range ls {
		_ = l.Close()
	}
}

func hasIPv6(ctx context.Context) bool {
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

// serve passes each connection on l to target until l is closed.
func serve(l net.Listener, target string) {
	for {
		c, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			continue
		}
		go pipe(c, target)
	}
}

func pipe(c net.Conn, target string) {
	defer func() { _ = c.Close() }()
	// Its own context: a connection outlives the Create that opened the
	// forwarder.
	d := net.Dialer{Timeout: 10 * time.Second}
	up, err := d.DialContext(context.Background(), "tcp4", target)
	if err != nil {
		return
	}
	defer func() { _ = up.Close() }()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(up, c)
		closeWrite(up)
		close(done)
	}()
	_, _ = io.Copy(c, up)
	closeWrite(c)
	<-done
}

// closeWrite tells the other side no more is coming, so a client that
// waits for EOF sees it.
func closeWrite(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
}
