package fleet

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// staleConductor answers each connection's first request and cuts the
// connection on its second, as a link that went down while the worker's
// kept-alive connection sat idle does: the worker finds out only once it
// has written its next request on it.
func staleConductor(t *testing.T) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	seen := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		again := seen[r.RemoteAddr]
		seen[r.RemoteAddr] = true
		mu.Unlock()
		if again {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		raw, err := workerproto.Encode(&workerproto.CheckInAnswer{})
		if err != nil {
			t.Errorf("encode: %v", err)
			return
		}
		_, _ = w.Write(raw)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A check-in whose kept-alive connection died while idle is sent again on
// a new one, rather than lost, since a heartbeat may be sent twice
// (the first check-in after a dropped link failed with
// "connection reset by peer").
func TestACheckInOnAConnectionThatDiedWhileIdleIsSentAgain(t *testing.T) {
	t.Parallel()
	srv := staleConductor(t)
	c := &Client{Base: srv.URL, HTTP: &http.Client{Transport: &http.Transport{}}, Machine: "ann-mbp"}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i := range 2 {
		if _, err := c.CheckIn(ctx, workerproto.Heartbeat{Machine: "ann-mbp", At: time.Now().UTC()}); err != nil {
			t.Fatalf("check-in %d: %v", i+1, err)
		}
	}
}
