package link

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadOrCreateKeepsOneKeyPrivateToItsOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "link", "key")
	first, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("key file mode %v, want 0600", mode)
	}
	again, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	if first.Fingerprint() != again.Fingerprint() {
		t.Errorf("fingerprint changed on reload: %s then %s", first.Fingerprint(), again.Fingerprint())
	}
	if !strings.HasPrefix(first.Fingerprint(), "SHA256:") {
		t.Errorf("fingerprint %q does not name its hash", first.Fingerprint())
	}
	other := newIdentity(t)
	if other.Fingerprint() == first.Fingerprint() {
		t.Error("two keys share a fingerprint")
	}
}

func TestLoadOrCreateRefusesAKeyOthersCanRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if _, err := LoadOrCreate(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(path); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Errorf("a key others can read loaded: %v", err)
	}
}

func TestLoadOrCreateRefusesAFileThatIsNotAKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(path); err == nil {
		t.Error("a file that is not a key loaded")
	}
}

// echoServer serves TLS with cfg, writing "ok" to every connection that
// completes its handshake.
func echoServer(t *testing.T, cfg *tls.Config) string {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				if err := c.(*tls.Conn).HandshakeContext(context.Background()); err == nil {
					_, _ = c.Write([]byte("ok"))
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func handshake(ctx context.Context, addr string, cfg *tls.Config) error {
	d := tls.Dialer{Config: cfg, NetDialer: &net.Dialer{Timeout: 2 * time.Second}}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	b, err := io.ReadAll(c)
	if err != nil && len(b) == 0 {
		return fmt.Errorf("read: %w", err)
	}
	if string(b) != "ok" {
		return errors.New("the server refused the connection")
	}
	return nil
}

func TestBothEndsCheckTheOthersIdentity(t *testing.T) {
	conductor, worker, stranger, impostor := newIdentity(t), newIdentity(t), newIdentity(t), newIdentity(t)
	allow := func(fp string) error {
		if fp != worker.Fingerprint() {
			return errors.New("no approved machine has this key")
		}
		return nil
	}
	genuine := echoServer(t, conductor.ServerTLS(allow))
	fake := echoServer(t, impostor.ServerTLS(func(string) error { return nil }))
	ctx := context.Background()
	tests := []struct {
		name    string
		addr    string
		cfg     *tls.Config
		refused bool
	}{
		{"the approved worker reaches the conductor", genuine, worker.ClientTLS(conductor.Fingerprint()), false},
		{"a machine without the right key is refused", genuine, stranger.ClientTLS(conductor.Fingerprint()), true},
		{"a machine with no key is refused", genuine, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13}, true}, //nolint:gosec // the test's keyless client
		{"an impostor conductor is refused", fake, worker.ClientTLS(conductor.Fingerprint()), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handshake(ctx, tt.addr, tt.cfg)
			if tt.refused && err == nil {
				t.Fatal("the connection was let through")
			}
			if !tt.refused && err != nil {
				t.Fatalf("the connection was refused: %v", err)
			}
		})
	}
}

func TestPeerFingerprintIsTheKeyAConnectionShowed(t *testing.T) {
	conductor, worker := newIdentity(t), newIdentity(t)
	seen := make(chan string, 1)
	addr := echoServer(t, conductor.ServerTLS(func(fp string) error { seen <- fp; return nil }))
	if err := handshake(context.Background(), addr, worker.ClientTLS(conductor.Fingerprint())); err != nil {
		t.Fatal(err)
	}
	if got := <-seen; got != worker.Fingerprint() {
		t.Errorf("the conductor saw %s, the worker is %s", got, worker.Fingerprint())
	}
}

func newIdentity(t *testing.T) *Identity {
	t.Helper()
	id, err := LoadOrCreate(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	return id
}
