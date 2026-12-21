package scheduler

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A backend producer in o/api freezing its API starts the web consumer in
// o/web before the producer merges, or even finishes building, and the web
// builder's brief carries the frozen contract text, since the contract file
// is in o/api.
func TestFrozenBackendAPIStartsTheWebConsumerBeforeTheProducerMerges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	lr, s := newLaneRig(t)
	lr.backendAPI(t)
	lr.builder.hold = true
	done := runAsync(ctx, s)

	if got := started(t, lr.rig); got != "DEV-1" {
		t.Fatalf("first build = %s, want the o/api producer", got)
	}
	waitFor(t, "DEV-2 queued for the contract", func() bool {
		tk, err := lr.store.GetTicket(ctx, lr.runID, "DEV-2")
		return err == nil && tk.State == StateQueued && strings.HasPrefix(tk.Waits, "waits for a frozen contract on ")
	})
	const text = "GET /tickets returns [{id, title}]\n"
	if _, err := lr.store.ProposeContract(ctx, lr.runID, "o/api:api", "builder-DEV-1", text); err != nil {
		t.Fatal(err)
	}
	if err := lr.store.FreezeContract(ctx, lr.runID, "o/api:api", 1); err != nil {
		t.Fatal(err)
	}
	select {
	case key := <-lr.builder.startedCh:
		if key != "DEV-2" {
			t.Fatalf("second build = %s, want the o/web consumer", key)
		}
	case <-time.After(waitLimit):
		t.Fatal("the o/web consumer did not start once o/api froze the contract")
	}
	if tk := lr.ticket(t, "DEV-1"); tk.State != StateBuilding {
		t.Errorf("DEV-1 = %s when DEV-2 started, want still building", tk.State)
	}
	lr.assertContractBriefs(t, text)

	close(lr.builder.release)
	waitFor(t, "both pull requests open", func() bool {
		_, api := lr.shipper.prOf("DEV-1")
		_, web := lr.webShip.prOf("DEV-2")
		return api && web
	})
	lr.webShip.merge("DEV-2")
	lr.shipper.merge("DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// backendAPI adds o/api's api surface, produced by DEV-1 in o/api and
// consumed by DEV-2 in o/web.
func (lr *laneRig) backendAPI(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if err := lr.store.SaveSurface(ctx, store.Surface{RunID: lr.runID, Repo: "o/api", Name: "api", Paths: []string{"api/"},
		Contract: "docs/contracts/api.md"}); err != nil {
		t.Fatal(err)
	}
	for key, rel := range map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes} {
		if err := lr.store.LinkTicketSurface(ctx, store.TicketSurface{RunID: lr.runID, TicketKey: key, Repo: "o/api", Surface: "api", Relation: rel}); err != nil {
			t.Fatal(err)
		}
	}
}

// assertContractBriefs checks the web consumer's brief carries the frozen
// contract text and the producer's does not.
func (lr *laneRig) assertContractBriefs(t *testing.T, text string) {
	t.Helper()
	brief := lr.builder.briefOf(t, "DEV-2")
	for _, want := range []string{"o/api:api", "v1", text} {
		if !strings.Contains(brief, want) {
			t.Errorf("DEV-2's brief does not carry %q:\n%s", want, brief)
		}
	}
	if b := lr.builder.briefOf(t, "DEV-1"); strings.Contains(b, text) {
		t.Errorf("the producer's brief carries the contract it writes:\n%s", b)
	}
}

// briefOf is the brief key's first build started with.
func (f *fakeBuilder) briefOf(t *testing.T, key string) string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, req := range f.starts {
		if keyOf(req.Dir) == key {
			return req.Brief
		}
	}
	t.Fatalf("%s never started", key)
	return ""
}
