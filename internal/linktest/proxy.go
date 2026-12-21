// Package linktest is a test helper for worker machines: a TCP
// proxy put between a worker and its conductor, whose link a test can
// delay, drop, partition and restore, so the parts that keep machines
// connected are tested against a bad network on one machine.
package linktest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// Proxy forwards each connection made to Addr to its target.
//
// SetDelay holds every chunk that passes, each way, for a while. Drop cuts
// every open connection, as a link that went down does; new ones still
// pass. Partition passes nothing, on open or new connections, until
// Restore, which then delivers what was held, as TCP retransmitting
// would. Restore also ends any delay.
type Proxy struct {
	ln     net.Listener
	target string

	mu          sync.Mutex
	wake        *sync.Cond
	delay       time.Duration
	partitioned bool
	held        int
	closed      bool
	links       map[*link]struct{}
}

// Start starts a proxy to target on a free loopback port. ctx bounds the
// proxy's dials to the target; Close stops it.
func Start(ctx context.Context, target string) (*Proxy, error) {
	return StartOn(ctx, "127.0.0.1:0", target)
}

// StartOn starts a proxy to target listening on addr.
func StartOn(ctx context.Context, addr, target string) (*Proxy, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("start a proxy to %s: %w", target, err)
	}
	p := &Proxy{ln: ln, target: target, links: map[*link]struct{}{}}
	p.wake = sync.NewCond(&p.mu)
	go p.accept(ctx)
	return p, nil
}

// Addr is the address to connect to instead of the target.
func (p *Proxy) Addr() string { return p.ln.Addr().String() }

// SetDelay holds each chunk that passes for d, each way.
func (p *Proxy) SetDelay(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.delay = d
}

// Partition stops everything passing until Restore.
func (p *Proxy) Partition() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.partitioned = true
}

// Restore ends a partition and any delay.
func (p *Proxy) Restore() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.partitioned, p.delay = false, 0
	p.wake.Broadcast()
}

// Drop closes every open connection.
func (p *Proxy) Drop() {
	p.mu.Lock()
	links := make([]*link, 0, len(p.links))
	for l := range p.links {
		links = append(links, l)
	}
	p.mu.Unlock()
	for _, l := range links {
		l.close()
	}
	p.mu.Lock()
	p.wake.Broadcast()
	p.mu.Unlock()
}

// Close stops the proxy and closes every connection.
func (p *Proxy) Close() error {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	err := p.ln.Close()
	p.Drop()
	if err != nil && !errors.Is(err, net.ErrClosed) {
		return fmt.Errorf("close the proxy to %s: %w", p.target, err)
	}
	return nil
}

func (p *Proxy) accept(ctx context.Context) {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		go p.serve(ctx, c)
	}
}

// serve forwards one client connection, dialling the target only once the
// link lets anything pass.
func (p *Proxy) serve(ctx context.Context, client net.Conn) {
	l := &link{client: client, done: make(chan struct{})}
	if !p.add(l) {
		l.close()
		return
	}
	defer p.remove(l)
	if _, ok := p.pass(l); !ok {
		l.close()
		return
	}
	var d net.Dialer
	server, err := d.DialContext(ctx, "tcp", p.target)
	if err != nil {
		l.close()
		return
	}
	if !l.setServer(server) {
		return
	}
	go p.pump(l, server, client)
	p.pump(l, client, server)
	<-l.done
}

func (p *Proxy) add(l *link) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.links[l] = struct{}{}
	return true
}

func (p *Proxy) remove(l *link) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.links, l)
}

// pass waits while the link is partitioned and says the delay to hold a
// chunk for, or false once the connection or the proxy closed.
func (p *Proxy) pass(l *link) (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.partitioned && !p.closed && !l.isDone() {
		p.held++
		p.wake.Wait()
		p.held--
	}
	return p.delay, !p.closed && !l.isDone()
}

// Held is how many connections the partition holds now, each a new one
// or a chunk on its way: a test waits for one to cut the link while a
// call is on it, not after a fixed time.
func (p *Proxy) Held() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.held
}

// pump copies src to dst through the link's state until either side ends,
// then closes both.
func (p *Proxy) pump(l *link, dst, src net.Conn) {
	defer l.close()
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 && !p.forward(l, dst, buf[:n]) {
			return
		}
		if err != nil {
			return
		}
	}
}

// forward writes chunk to dst once the link lets it pass and its delay is
// over, saying false when the link ended first or the write failed.
func (p *Proxy) forward(l *link, dst net.Conn, chunk []byte) bool {
	delay, ok := p.pass(l)
	if !ok {
		return false
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-l.done:
			return false
		}
	}
	_, err := dst.Write(chunk)
	return err == nil
}

// link is one client connection and, once dialled, its target's.
type link struct {
	client net.Conn
	done   chan struct{}

	mu     sync.Mutex
	server net.Conn
	ended  bool
}

// setServer records the target's connection, or closes it and says false
// when the link already ended.
func (l *link) setServer(c net.Conn) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ended {
		_ = c.Close()
		return false
	}
	l.server = c
	return true
}

func (l *link) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ended {
		return
	}
	l.ended = true
	close(l.done)
	_ = l.client.Close()
	if l.server != nil {
		_ = l.server.Close()
	}
}

func (l *link) isDone() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}
