package app

import (
	"context"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A server that closes while a run is starting stops that run too. Its
// start registers the run after Close cancelled the runs it knew, so
// without this the run builds on and a later wait for it never ends: make
// test hung in TestARerouteToAKeptProjectPlansAndStartsARun's cleanup,
// which closes the server as the reroute's run starts. The run is marked
// to continue when the server next starts, as Close marks the others.
func TestARunStartingAsTheServerClosesIsStoppedToContinue(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	stopped := make(chan struct{})
	var started store.Run
	f.b.start = func(ctx context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
		closed := make(chan struct{})
		go func() { f.b.Close(); close(closed) }()
		<-closed
		r, err := f.st.CreateRun(ctx, store.Run{Epic: o.Project, StartedBy: "n", State: store.RunRunning, Repo: o.GitHubRepo})
		started = r
		return r, func(ctx context.Context) error {
			<-ctx.Done()
			close(stopped)
			return nil
		}, err
	}
	if _, err := f.b.StartRun(ctx, cli.RunOptions{Project: "Next", GitHubRepo: "o/r"}); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the run started as the server closed is still building")
	}
	rs, err := f.st.RunStart(ctx, started.ID)
	if err != nil || !rs.OnServerStart {
		t.Errorf("run %d's start = %+v, %v; want it marked to continue when the server next starts", started.ID, rs, err)
	}
}
