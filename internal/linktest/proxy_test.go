package linktest

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

// listen listens on a free loopback port.
func listen(t *testing.T) net.Listener {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

// echo starts a server that writes back each line it reads.
func echo(t *testing.T) string {
	t.Helper()
	ln := listen(t)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().String()
}

func start(t *testing.T) *Proxy {
	t.Helper()
	p, err := Start(context.Background(), echo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

type client struct {
	c net.Conn
	r *bufio.Reader
}

// connect dials addr, waiting at most a second.
func connect(addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: time.Second}
	c, err := d.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}
	return c, nil
}

func dial(t *testing.T, p *Proxy) client {
	t.Helper()
	c, err := connect(p.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return client{c: c, r: bufio.NewReader(c)}
}

// say sends line and reads the echo, waiting at most wait.
func (c client) say(line string, wait time.Duration) (string, error) {
	if _, err := c.c.Write([]byte(line + "\n")); err != nil {
		return "", fmt.Errorf("send %q: %w", line, err)
	}
	return c.read(wait)
}

func (c client) read(wait time.Duration) (string, error) {
	_ = c.c.SetReadDeadline(time.Now().Add(wait))
	got, err := c.r.ReadString('\n')
	if err != nil {
		return got, fmt.Errorf("read: %w", err)
	}
	return got, nil
}

const long = 5 * time.Second

func TestProxyPassesTraffic(t *testing.T) {
	t.Parallel()
	c := dial(t, start(t))
	if got, err := c.say("hello", long); err != nil || got != "hello\n" {
		t.Fatalf("echo = %q, %v; want hello", got, err)
	}
}

func TestProxyDelays(t *testing.T) {
	t.Parallel()
	p := start(t)
	c := dial(t, p)
	p.SetDelay(150 * time.Millisecond)
	began := time.Now()
	if got, err := c.say("slow", long); err != nil || got != "slow\n" {
		t.Fatalf("echo = %q, %v", got, err)
	}
	// Delayed each way.
	if took := time.Since(began); took < 300*time.Millisecond {
		t.Errorf("round trip took %s; want at least 300ms", took)
	}
	p.Restore()
	began = time.Now()
	if _, err := c.say("fast", long); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took >= 300*time.Millisecond {
		t.Errorf("after restore the round trip took %s; want no delay", took)
	}
}

// Dropping the link cuts every open connection; a new one goes through.
func TestProxyDrops(t *testing.T) {
	t.Parallel()
	p := start(t)
	c := dial(t, p)
	if _, err := c.say("one", long); err != nil {
		t.Fatal(err)
	}
	p.Drop()
	if got, err := c.read(long); err == nil {
		t.Fatalf("read after drop = %q; want the connection closed", got)
	} else if errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("read after drop timed out; want the connection closed at once")
	}
	if got, err := dial(t, p).say("two", long); err != nil || got != "two\n" {
		t.Errorf("a new connection after drop = %q, %v; want it to pass", got, err)
	}
}

// A partition passes nothing, on open or new connections, until it is
// restored; what was sent meanwhile then arrives, as TCP's would.
func TestProxyPartitionsAndRestores(t *testing.T) {
	t.Parallel()
	p := start(t)
	open := dial(t, p)
	if _, err := open.say("before", long); err != nil {
		t.Fatal(err)
	}
	p.Partition()
	if got, err := open.say("during", 200*time.Millisecond); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("echo during partition = %q, %v; want nothing", got, err)
	}
	fresh := dial(t, p)
	if got, err := fresh.say("new", 200*time.Millisecond); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a new connection during partition echoed %q, %v; want nothing", got, err)
	}
	p.Restore()
	if got, err := open.read(long); err != nil || got != "during\n" {
		t.Errorf("open connection after restore = %q, %v; want the held line", got, err)
	}
	if got, err := fresh.read(long); err != nil || got != "new\n" {
		t.Errorf("new connection after restore = %q, %v; want the held line", got, err)
	}
}

// Held counts what a partition holds, so a test can cut the link while a
// call is on it: a chunk sent on an open connection, then a new
// connection, and nothing once the partition ends.
func TestProxyHeldCountsWhatAPartitionHolds(t *testing.T) {
	t.Parallel()
	p := start(t)
	open := dial(t, p)
	if _, err := open.say("before", long); err != nil {
		t.Fatal(err)
	}
	p.Partition()
	if n := p.Held(); n != 0 {
		t.Fatalf("held %d with nothing sent; want 0", n)
	}
	if _, err := open.c.Write([]byte("during\n")); err != nil {
		t.Fatal(err)
	}
	waitHeld(t, p, 1)
	fresh := dial(t, p)
	waitHeld(t, p, 2)
	p.Restore()
	waitHeld(t, p, 0)
	if got, err := open.read(long); err != nil || got != "during\n" {
		t.Errorf("open connection after restore = %q, %v; want the held line", got, err)
	}
	if got, err := fresh.say("new", long); err != nil || got != "new\n" {
		t.Errorf("new connection after restore = %q, %v; want it to pass", got, err)
	}
}

// waitHeld waits until p holds n, failing past a backstop far above any
// real wait.
func waitHeld(t *testing.T, p *Proxy, n int) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); p.Held() != n; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the partition holds %d; want %d", p.Held(), n)
		}
	}
}

// Closing the proxy ends its connections, even partitioned ones, and
// refuses new ones.
func TestProxyCloses(t *testing.T) {
	t.Parallel()
	p := start(t)
	c := dial(t, p)
	p.Partition()
	_, _ = c.c.Write([]byte("held\n"))
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := c.read(long); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("read after close = %q, %v; want the connection closed", got, err)
	}
	if c, err := connect(p.Addr()); err == nil {
		_ = c.Close()
		t.Error("the closed proxy took a connection")
	}
}

func TestStartRefusesABadAddress(t *testing.T) {
	t.Parallel()
	if _, err := StartOn(context.Background(), "256.0.0.1:0", "127.0.0.1:1"); err == nil {
		t.Error("StartOn listened on a bad address")
	}
}

// A target that refuses leaves the client's connection closed.
func TestProxyClosesWhenTheTargetRefuses(t *testing.T) {
	t.Parallel()
	ln := listen(t)
	dead := ln.Addr().String()
	_ = ln.Close()
	p, err := Start(context.Background(), dead)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	if got, err := dial(t, p).say("anyone", long); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("echo = %q, %v; want the connection closed", got, err)
	}
}
