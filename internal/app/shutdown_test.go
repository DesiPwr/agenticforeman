package app

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// A gh call that never returns must not keep afm serve from stopping: the
// merge in flight is abandoned at its limit and recorded as unknown, with a
// message telling the person to check the pull request.
func TestShutdownEndsAMergeWhoseGitHubCallHangs(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	const limit = 300 * time.Millisecond
	f.b.cfg.MergeLimit = limit
	f.prs.hang = true
	merging := make(chan struct{})
	f.prs.onMerge = func() { close(merging) }
	s, err := api.NewServer(f.b, api.ServerConfig{Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l := listen(t)
	served := make(chan error, 1)
	go func() { served <- serveHTTP(ctx, l, s.Handler()) }()
	c, err := api.NewClient("http://"+l.Addr().String(), "tok", nil)
	if err != nil {
		t.Fatal(err)
	}
	merged := make(chan error, 1)
	go func() {
		_, err := c.Merge(context.Background(), api.Latest, "DEV-28", api.MergeOptions{Method: "squash"})
		merged <- err
	}()
	<-merging
	stopping := time.Now()
	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("serveHTTP = %v", err)
		}
	case <-time.After(waitLimit):
		t.Fatal("shutdown is still waiting for the hung merge")
	}
	if took := time.Since(stopping); took > limit+2*time.Second {
		t.Errorf("shutdown took %s, want about the merge limit %s", took, limit)
	}
	if err := <-merged; err == nil || !strings.Contains(err.Error(), "check pull request #8") {
		t.Errorf("Merge = %v, want an error telling the person to check the pull request", err)
	}
	evs, err := f.st.ListSubjectEvents(context.Background(), f.run.ID, "DEV-28", EventOperatorMergeUnknown)
	if err != nil || len(evs) != 1 || !strings.Contains(evs[0].Body, "check pull request #8") {
		t.Fatalf("unknown-merge events = %+v, %v; want one telling the person to check the pull request", evs, err)
	}
}

// TestServeHTTPWaitsForCallsInFlight shuts the server down while one call
// is still working, as a run being prepared is, and an event stream is
// open. Serving must end only once the call has returned, so the store
// closed after it is never written to closed, and the open stream must not
// hold shutdown up.
func TestServeHTTPWaitsForCallsInFlight(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var finished atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		// Preparing a run carries on past shutdown: it must finish, and be
		// recorded, before the store closes.
		<-release
		finished.Store(true)
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/stream", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- serveHTTP(ctx, l, mux) }()
	base := "http://" + l.Addr().String()

	stream := get(t, base+"/stream")
	defer func() { _ = stream.Body.Close() }()
	slow, err := http.NewRequestWithContext(context.Background(), http.MethodGet, base+"/slow", nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if resp, err := http.DefaultClient.Do(slow); err == nil {
			_ = resp.Body.Close()
		}
	}()
	<-started
	cancel()
	// The server ends the stream once shutdown has begun, not left hanging.
	if _, err := bufio.NewReader(stream.Body).ReadByte(); err == nil {
		t.Fatal("the event stream is still open")
	}
	select {
	case err := <-served:
		t.Fatalf("serving ended while a call was still working: %v", err)
	default:
	}
	close(release)
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("serveHTTP = %v", err)
		}
	case <-time.After(waitLimit):
		t.Fatal("shutdown waited on the open event stream")
	}
	if !finished.Load() {
		t.Fatal("serving ended while a call was still working")
	}
}

func get(t *testing.T, url string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}
