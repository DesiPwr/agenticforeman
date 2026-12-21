package workers

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// reclaimer records each lease taken back and takes it back in the
// store, as the conductor's desk does while ending the build waiting on it.
type reclaimer struct {
	st *store.Store

	mu    sync.Mutex
	taken []string
}

func (r *reclaimer) Revoke(ctx context.Context, lease, why string) error {
	r.mu.Lock()
	r.taken = append(r.taken, lease+": "+why)
	r.mu.Unlock()
	return r.st.RevokeMachineLease(ctx, lease, why) //nolint:wrapcheck // a test double
}

func (r *reclaimer) Taken() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.taken)
}

// The operator pausing or removing a machine takes its leases back
// through the reclaimer, the conductor's desk, so the build waiting on
// each ends and its ticket is placed again, rather than only in the
// record, where the build would wait for the run to end.
func TestPauseAndRemoveTakeLeasesBackThroughTheReclaimer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		name string
		hold func(f fixture) error
		says string
	}{
		{"pause", func(f fixture) error {
			_, err := f.svc.PauseWorker(ctx, "box", api.WorkerHold{By: "ann"})
			return err //nolint:wrapcheck // a test
		}, "was paused"},
		{"remove", func(f fixture) error {
			_, err := f.svc.RemoveWorker(ctx, "box", api.WorkerRemove{By: "ann"})
			return err //nolint:wrapcheck // a test
		}, "was removed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			rec := &reclaimer{st: f.st}
			f.svc.cfg.Reclaim = rec
			box, run := f.machine(t, "box", store.MachineOnline)
			l := f.lease(t, box, run, "DEV-1")
			if err := c.hold(f); err != nil {
				t.Fatal(err)
			}
			got := rec.Taken()
			if len(got) != 1 || !strings.HasPrefix(got[0], l.ID+": ") || !strings.Contains(got[0], c.says) {
				t.Errorf("taken back = %v; want lease %s, saying it %s", got, l.ID, c.says)
			}
		})
	}
}
