package app

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

// tlsHandshake is the first byte of every TLS connection: a handshake
// record. A plain HTTP request starts with its method's letters.
const tlsHandshake = 0x16

// firstByteWait is how long a connection to the workers port may take to
// say its first byte before it is closed.
const firstByteWait = 10 * time.Second

// splitTLS shares ln between the link and joining: a connection that
// opens with a TLS handshake is accepted by tlsLn, any other by plainLn.
// A machine joins before it has a key the link lets in, so joining is
// plain HTTP on the one port workers already reach (and the firewall
// already lets in). Closing either closes ln and both.
func splitTLS(ln net.Listener, wait time.Duration) (tlsLn, plainLn net.Listener) {
	s := &splitPort{ln: ln, wait: wait, done: make(chan struct{})}
	s.tls = &portSide{port: s, conns: make(chan net.Conn)}
	s.plain = &portSide{port: s, conns: make(chan net.Conn)}
	go s.accept()
	return s.tls, s.plain
}

type splitPort struct {
	ln         net.Listener
	wait       time.Duration
	done       chan struct{}
	once       sync.Once
	tls, plain *portSide
}

func (s *splitPort) close() error {
	err := net.ErrClosed
	s.once.Do(func() {
		close(s.done)
		err = s.ln.Close()
	})
	return err //nolint:wrapcheck // a listener's own error
}

func (s *splitPort) accept() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			_ = s.close()
			return
		}
		go s.sort(c)
	}
}

// sort hands c to the side its first byte says, or closes it when it says
// nothing in time or the port has closed.
func (s *splitPort) sort(c net.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(s.wait))
	r := bufio.NewReader(c)
	first, err := r.Peek(1)
	_ = c.SetReadDeadline(time.Time{})
	if err != nil {
		_ = c.Close()
		return
	}
	side := s.plain
	if first[0] == tlsHandshake {
		side = s.tls
	}
	select {
	case side.conns <- &peekedConn{Conn: c, r: r}:
	case <-s.done:
		_ = c.Close()
	}
}

// portSide is one side of a split port.
type portSide struct {
	port  *splitPort
	conns chan net.Conn
}

func (p *portSide) Accept() (net.Conn, error) {
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.port.done:
		return nil, net.ErrClosed
	}
}

func (p *portSide) Close() error   { return p.port.close() }
func (p *portSide) Addr() net.Addr { return p.port.ln.Addr() }

// peekedConn reads the bytes sort peeked before the rest of the connection.
type peekedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekedConn) Read(b []byte) (int, error) { return c.r.Read(b) } //nolint:wrapcheck // the connection's own error

// serveJoin answers a joining machine's calls on ln with h until ctx ends.
func serveJoin(ctx context.Context, ln net.Listener, h http.Handler, log *slog.Logger) {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug)}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	go func() {
		err := srv.Serve(ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			log.Error("joining on the workers port stopped", "err", err)
		}
	}()
}
