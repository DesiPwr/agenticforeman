package worker

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// fakeQueue is the conductor's check queue as a worker reaches it: it
// keeps a check waiting for its first polls, then admits it.
type fakeQueue struct {
	mu      sync.Mutex
	asks    []workerproto.CheckAdmit
	done    []workerproto.CheckDone
	waitFor int
}

func (f *fakeQueue) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	m, err := workerproto.Decode(raw)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch v := m.(type) {
	case *workerproto.CheckAdmit:
		if r.URL.Path != "/workers/ann/checks/admit" {
			http.NotFound(w, r)
			return
		}
		f.asks = append(f.asks, *v)
		ans := &workerproto.CheckAdmitAnswer{Admitted: len(f.asks) > f.waitFor, Why: "waits for room on ann to run make test"}
		out, _ := workerproto.Encode(ans)
		_, _ = w.Write(out)
	case *workerproto.CheckDone:
		if r.URL.Path != "/workers/ann/checks/done" {
			http.NotFound(w, r)
			return
		}
		f.done = append(f.done, *v)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "unexpected", http.StatusBadRequest)
	}
}

// A worker's in-stack check waits in the conductor's check queue, asking
// again under one ID until it is admitted, and tells the conductor what
// the check used when it ends: the worker never admits a check itself.
func TestAWorkersCheckWaitsInTheConductorsQueue(t *testing.T) {
	t.Parallel()
	q := &fakeQueue{waitFor: 2}
	srv := httptest.NewServer(q)
	t.Cleanup(srv.Close)
	a := conductorQueue{c: NewClient(srv.URL, "ann", token("t"), nil), lease: "L1", repo: "acme/web", every: time.Millisecond}
	done, err := a.AdmitCheck(context.Background(), "DEV-7", "in-stack: make test")
	if err != nil {
		t.Fatal(err)
	}
	done(context.Background(), sandbox.CheckRun{Passed: true, Cores: 2.5, CoresPeak: 4, MemoryPeak: 3 << 30})
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.asks) != 3 {
		t.Fatalf("asked %d times; want it to wait through two answers and start on the third", len(q.asks))
	}
	id := q.asks[0].ID
	for _, ask := range q.asks {
		if ask.ID != id || id == "" || ask.Lease != "L1" || ask.Check != "in-stack: make test" || ask.Repo != "acme/web" || ask.Machine != "ann" {
			t.Errorf("ask = %+v; want each poll the same ask under one ID", ask)
		}
	}
	if len(q.done) != 1 || q.done[0].ID != id || q.done[0].Cores != 2.5 || q.done[0].CoresPeak != 4 || q.done[0].MemoryPeak != 3<<30 {
		t.Errorf("done = %+v; want the check's end with what it measured", q.done)
	}
}

// A check whose build stops while it waits stops waiting.
func TestAWorkersCheckStopsWaitingWhenItsBuildStops(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(&fakeQueue{waitFor: 1 << 30})
	t.Cleanup(srv.Close)
	a := conductorQueue{c: NewClient(srv.URL, "ann", token("t"), nil), lease: "L1", repo: "acme/web", every: time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := a.AdmitCheck(ctx, "DEV-7", "make test"); err == nil {
		t.Error("the check was admitted with the queue never admitting it")
	}
}

// The stack file the agents' hub reads names the ticket's repo, so a
// worker's stack_test asks the conductor's queue with it.
func TestTheStackFileNamesTheRepo(t *testing.T) {
	j := &job{g: workerproto.WorkGrant{Ticket: workerproto.Ticket{Key: "DEV-7"}, Plan: workerproto.PlanPart{Repo: "acme/web"}}, a: &agents{}}
	path := filepath.Join(t.TempDir(), "stack.json")
	if err := j.writeStackFile(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f StackFile
	if err := json.Unmarshal(raw, &f); err != nil || f.Repo != "acme/web" || f.Ticket != "DEV-7" {
		t.Errorf("stack file = %+v, %v; want DEV-7 in acme/web", f, err)
	}
}

// The worker's check runner has a run_check's in-stack checks wait in the
// conductor's queue under the ticket's lease, as the gate's do.
func TestTheWorkersCheckRunnerAsksTheConductorsQueue(t *testing.T) {
	c := NewClient("http://conductor", "ann", token("t"), nil)
	j := &job{w: &Worker{c: c}, g: workerproto.WorkGrant{Lease: "LEASE1", Run: 3, Plan: workerproto.PlanPart{Repo: "acme/web"}}}
	q, ok := j.checkConfig().Admit.(conductorQueue)
	if !ok || q.c != c || q.lease != "LEASE1" || q.repo != "acme/web" {
		t.Errorf("admit = %#v; want the conductor's queue under LEASE1 for acme/web", j.checkConfig().Admit)
	}
}
