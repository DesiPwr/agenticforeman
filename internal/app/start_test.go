package app

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStartServerLeavesOneThatIsUpAlone(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.NotFoundHandler())
	defer ts.Close()
	addr := strings.TrimPrefix(ts.URL, "http://")
	log := filepath.Join(t.TempDir(), "serve.log")
	if err := startServer(t.Context(), addr, []string{"false"}, log, time.Second); err != nil {
		t.Fatalf("startServer of one up = %v, want nil", err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Error("startServer started a command for a server already up")
	}
}

func TestStartServerWaitsUntilItAnswers(t *testing.T) {
	t.Parallel()
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	// The command stands for afm serve; the server comes up once it has
	// been started, which opens its log first.
	log := filepath.Join(t.TempDir(), "serve.log")
	go func() {
		if !eventually(func() bool { _, err := os.Stat(log); return err == nil }) {
			return
		}
		l, err := lc.Listen(t.Context(), "tcp", addr)
		if err != nil {
			return
		}
		_ = http.Serve(l, http.NotFoundHandler()) //nolint:gosec // G114: a test server, closed with the test
	}()
	if err := startServer(t.Context(), addr, []string{"sleep", "10"}, log, waitLimit); err != nil {
		t.Fatalf("startServer = %v, want nil once it answers", err)
	}
}

func TestStartServerNamesTheLogWhenItStops(t *testing.T) {
	t.Parallel()
	log := filepath.Join(t.TempDir(), "serve.log")
	err := startServer(t.Context(), "127.0.0.1:1", []string{"sh", "-c", "echo pack fails; exit 1"}, log, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), log) {
		t.Fatalf("startServer = %v, want an error naming %s", err, log)
	}
	if data, _ := os.ReadFile(log); !strings.Contains(string(data), "pack fails") {
		t.Errorf("log = %q, want the server's output", data)
	}
}
