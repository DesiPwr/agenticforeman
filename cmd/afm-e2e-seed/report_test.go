package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// fakeConductor keeps every report sent to it with the token it was sent.
type fakeConductor struct {
	mu   sync.Mutex
	got  []*workerproto.Resources
	auth []string
}

func (f *fakeConductor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m, err := workerproto.Decode(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.got, f.auth = append(f.got, m.(*workerproto.Resources)), append(f.auth, r.Header.Get("Authorization"))
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeConductor) reports() ([]*workerproto.Resources, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*workerproto.Resources{}, f.got...), append([]string{}, f.auth...)
}

// conductorStore is a conductor's store holding the approved worker name,
// as the e2e suite's worker scenario leaves it.
func conductorStore(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "afm.db")
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if _, err := st.CreateMachine(context.Background(), store.Machine{Name: name, Owner: "e2e", State: store.MachineOnline,
		SlotsOffered: 2, SlotsAllowed: 2}); err != nil {
		t.Fatal(err)
	}
	return path
}

// the e2e worker's reports come from this test-only
// command, never from afm serve. It issues the seeded worker a key of its
// own and reports this machine as that worker with it, every interval,
// its figures overridden by the test's file; never with the operator's
// token.
func TestReportWorkerReportsThisMachineWithItsOwnKey(t *testing.T) {
	t.Parallel()
	conductor := &fakeConductor{}
	ts := httptest.NewServer(conductor)
	t.Cleanup(ts.Close)
	o := reportOptions{Machine: "e2e-worker", Conductor: ts.URL, Store: conductorStore(t, "e2e-worker"),
		Figures: filepath.Join(t.TempDir(), "figures.json"), Every: 10 * time.Millisecond}
	if err := os.WriteFile(o.Figures, []byte(`{"disk_free_mb": 1000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- reportWorker(ctx, o) }()
	deadline := time.Now().Add(20 * time.Second)
	for got, _ := conductor.reports(); len(got) < 2 && time.Now().Before(deadline); got, _ = conductor.reports() {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("reportWorker: %v", err)
	}
	got, auth := conductor.reports()
	if len(got) < 2 {
		t.Fatalf("the conductor got %d reports; want one every interval", len(got))
	}
	if r := got[0]; r.Machine != "e2e-worker" || r.DiskFreeMB != 1000 || r.CPUs < 1 || r.MemoryTotalMB <= 0 {
		t.Errorf("report = %+v; want this machine's figures as e2e-worker, its disk the test's 1000", r)
	}
	key, ok := strings.CutPrefix(auth[0], "Bearer afm-machine:e2e-worker:")
	if !ok || key == "" {
		t.Fatalf("sent with %q; want the machine's own token", auth[0])
	}
	st, err := store.Open(context.Background(), o.Store)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	m, err := st.MachineByName(context.Background(), "e2e-worker")
	if err != nil || !workerjoin.SecretMatches(key, m.KeyHash) || !m.Serves("default") {
		t.Errorf("machine %+v, %v; want the key it sent issued to it, serving this server", m, err)
	}
}

// A report the test's file would rename is not sent; settings left out,
// or a machine the store does not hold, are refused before anything
// starts.
func TestReportWorkerRefusesARenameAndMissingSettings(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	figures := filepath.Join(dir, "figures.json")
	if err := os.WriteFile(figures, []byte(`{"machine": "other"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &workerproto.Resources{Machine: "e2e-worker"}
	if err := overrideFrom(figures, r); err == nil || r.Machine != "e2e-worker" {
		t.Errorf("a rename: %v, machine %q; want it refused and the name kept", err, r.Machine)
	}
	if err := overrideFrom(filepath.Join(dir, "none.json"), r); err != nil {
		t.Errorf("no file: %v; want nothing changed", err)
	}
	path := conductorStore(t, "e2e-worker")
	for _, o := range []reportOptions{{}, {Machine: "w"}, {Machine: "w", Conductor: "http://127.0.0.1:1"},
		{Machine: "nobody", Conductor: "http://127.0.0.1:1", Store: path}} {
		if err := reportWorker(context.Background(), o); err == nil {
			t.Errorf("reportWorker(%+v) started; want it refused", o)
		}
	}
}
