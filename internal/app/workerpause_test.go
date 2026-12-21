package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
	"github.com/DesiPwr/agenticforeman/internal/workers"
)

// The operator pausing or removing a worker takes its tickets back through
// the desk, so the build waiting on each ends at once and its ticket is
// placed again, rather than waiting for the run to end.
func TestPausingOrRemovingAWorkerEndsItsBuildsAtOnce(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		hold func(ctx context.Context, svc *workers.Service) error
	}{
		{"pause", func(ctx context.Context, svc *workers.Service) error {
			_, err := svc.PauseWorker(ctx, "ann-mbp", api.WorkerHold{By: "ann"})
			return err //nolint:wrapcheck // a test
		}},
		{"remove", func(ctx context.Context, svc *workers.Service) error {
			_, err := svc.RemoveWorker(ctx, "ann-mbp", api.WorkerRemove{By: "ann"})
			return err //nolint:wrapcheck // a test
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			svc, out := handedToAnn(ctx, t)
			if err := c.hold(ctx, svc); err != nil {
				t.Fatal(err)
			}
			// The desk polls the record hourly here, so the take-back
			// came through the desk, not the poll.
			select {
			case err := <-out:
				if !errors.Is(err, conductor.ErrLeaseRevoked) {
					t.Fatalf("hand = %v; want taken back", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("the build waiting on ann-mbp did not end at once on %s", c.name)
			}
		})
	}
}

// handedToAnn is a server's workers service over a desk, with DEV-12
// handed to the online worker ann-mbp and leased to it, and the outcome of
// that hand to come.
func handedToAnn(ctx context.Context, t *testing.T) (*workers.Service, <-chan error) {
	t.Helper()
	storePath := filepath.Join(t.TempDir(), "afm.db")
	st := seededStore(t, storePath)
	b := newBackend(st, backendConfig{})
	desk := conductor.New(st, conductor.Config{Poll: time.Hour})
	b.builds = &workerBuilds{desk: desk}
	svc, err := newWorkers(b, cli.ServeOptions{Store: storePath, Addr: "127.0.0.1:7999", Version: "v1"}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", Owner: "ann", State: store.MachineOnline,
		SlotsAllowed: 1, LastSeen: time.Now()}); err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-104", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	out := make(chan error, 1)
	go func() {
		_, err := desk.Hand(ctx, "ann-mbp", workerproto.WorkGrant{Run: run.ID, Ticket: workerproto.Ticket{Key: "DEV-12", Title: "Widgets"},
			Plan: workerproto.PlanPart{Repo: "o/api", Base: "main", Branch: "afm/dev-12"}})
		out <- err
	}()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if _, err := st.LiveMachineLease(ctx, "DEV-12"); err == nil {
			return svc, out
		}
	}
	t.Fatal("the hand granted no lease")
	return nil, nil
}
