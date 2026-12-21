package scheduler

import (
	"context"
	"slices"
	"testing"
)

// A stall retry is placed again as it starts, rather than going back to
// the worker the first build was placed on, which may since have gone
// offline or been paused: it goes to a worker with capacity now.
func TestAStallRetryIsPlacedAgain(t *testing.T) {
	t.Parallel()
	var repo *realRepo
	_, repo, s, remote, _ := remoteRig(t, &placeOn{machines: []string{"ann-mbp", "bob-mini"}}, map[string]workerBuild{
		"ann-mbp": func(RemoteBuild) workerSays {
			t.Error("the retry went back to ann-mbp, where the first build was placed")
			return workerSays{res: RemoteResult{Done: true}}
		},
		"bob-mini": func(b RemoteBuild) workerSays {
			pushStep(t, repo, b.Branch, "bob.txt")
			return workerSays{res: RemoteResult{Done: true}}
		},
	})
	ctx := context.Background()
	s.place(ctx, dev1)
	l := newLoop()
	l.retries[dev1.Key] = &stalled{t: dev1, attempt: 1}
	s.launchRetries(ctx, l)
	if !l.inflight[dev1.Key] {
		t.Fatalf("the retry did not start: inflight %v", l.inflight)
	}
	res := <-l.results
	if res.err != nil || res.pr == nil {
		t.Fatalf("result = %+v; want a pull request", res)
	}
	if got := remote.machines(); !slices.Equal(got, []string{"bob-mini"}) {
		t.Errorf("handed to %v; want bob-mini", got)
	}
}
