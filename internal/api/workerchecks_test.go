package api

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// checkBackend is a backend whose worker machines' in-stack checks wait in
// the conductor's check queue.
type checkBackend struct {
	buildBackend
}

func (b *checkBackend) WorkerCheckAdmit(_ context.Context, name string, a *workerproto.CheckAdmit) (*workerproto.CheckAdmitAnswer, error) {
	return &workerproto.CheckAdmitAnswer{Admitted: a.ID == "c2", Why: "waits for room on " + name},
		b.note("admit " + name + " " + a.ID + " " + a.Check)
}

func (b *checkBackend) WorkerCheckDone(_ context.Context, name string, d *workerproto.CheckDone) error {
	return b.note(fmt.Sprintf("done %s %s %.1f", name, d.ID, d.Cores))
}

// A worker's in-stack check asks the conductor's check queue for room, and
// says when it ended; a server whose backend has no queue answers 404.
func TestWorkerCheckRoutes(t *testing.T) {
	t.Parallel()
	b := &checkBackend{}
	ts := buildServer(t, b, nil)
	ask := func(id string) *workerproto.CheckAdmitAnswer {
		t.Helper()
		got := call(t, ts, "POST", "/workers/ann/checks/admit", envelope(t, &workerproto.CheckAdmit{Machine: "ann", Lease: "L1", ID: id, Check: "make test"}))
		m, err := workerproto.Decode([]byte(strings.TrimSpace(got.body)))
		if got.code != 200 || err != nil {
			t.Fatalf("admit: %d %s (%v); want the queue's answer", got.code, got.body, err)
		}
		return m.(*workerproto.CheckAdmitAnswer)
	}
	if a := ask("c1"); a.Admitted || a.Why != "waits for room on ann" {
		t.Errorf("c1 = %+v; want it waiting, saying why", a)
	}
	if a := ask("c2"); !a.Admitted {
		t.Errorf("c2 = %+v; want it admitted", a)
	}
	done := envelope(t, &workerproto.CheckDone{Machine: "ann", Lease: "L1", ID: "c2", Cores: 2.5})
	if got := call(t, ts, "POST", "/workers/ann/checks/done", done); got.code != 204 {
		t.Errorf("done: %d %s; want 204", got.code, got.body)
	}
	if bad := call(t, ts, "POST", "/workers/ann/checks/admit", envelope(t, &workerproto.CheckAdmit{Machine: "bob", ID: "c3"})); bad.code != 400 {
		t.Errorf("another machine's ask: %d %s; want 400", bad.code, bad.body)
	}
	want := []string{"admit ann c1 make test", "admit ann c2 make test", "done ann c2 2.5"}
	if strings.Join(b.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %q; want %q", b.calls, want)
	}
	plain := buildServer(t, &buildBackend{}, nil)
	if got := call(t, plain, "POST", "/workers/ann/checks/admit", envelope(t, &workerproto.CheckAdmit{Machine: "ann", ID: "c1"})); got.code != 404 {
		t.Errorf("no queue: %d %s; want 404", got.code, got.body)
	}
}
