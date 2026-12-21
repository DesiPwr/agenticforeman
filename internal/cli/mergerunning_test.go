package cli

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// runningAPI is mergeAPI whose pull request has a CI fix round running on
// it, as the server says: not ready, the round its first wait. Its merges
// record whether they asked for the round to stop.
type runningAPI struct{ mergeAPI }

func (b *runningAPI) MergeCheck(_ context.Context, r api.RunRef, key, repo string) (api.MergePR, error) {
	p := b.pr(key, 4, 0)
	p.Ready, p.Running = false, "CI fix round 1"
	p.Waits = []string{"CI fix round 1 is running on " + key + "'s pull request #4: wait for it to finish, or merge anyway with afm merge " +
		key + " --stop-running, which stops it first"}
	return p, b.record("check %s %s %s", r, key, repo)
}

func (b *runningAPI) Merge(ctx context.Context, r api.RunRef, key string, o api.MergeOptions) (api.MergeResult, error) {
	if o.Unconfirmed {
		return b.mergeAPI.Merge(ctx, r, key, o)
	}
	return api.MergeResult{Ticket: key, URL: "u", Commit: "abc"}, b.record("merge %s %s by %s stop running %v", r, key, o.By, o.StopRunning)
}

// While afm runs a round on a pull request, afm merge refuses, naming it
// and the flag; with --stop-running it asks to confirm merging it with the
// round stopped first, and asks the server for that.
func TestMergeWhileARoundRuns(t *testing.T) {
	b := &runningAPI{}
	a, stdout, stderr := apiApp(t, b)
	a.Getenv = func(k string) string { return map[string]string{"USER": "naresh"}[k] }
	if code := a.Run(context.Background(), []string{"merge", "--yes", "DEV-1"}); code == exitOK {
		t.Fatal("exit 0 while a fix round runs on the pull request")
	}
	for _, want := range []string{"CI fix round 1 is running", "wait for it to finish", "afm merge DEV-1 --stop-running"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr %q lacks %q", stderr.String(), want)
		}
	}
	if code := a.Run(context.Background(), []string{"merge", "--yes", "--stop-running", "DEV-1"}); code != exitOK {
		t.Fatalf("exit %d with --stop-running, stderr %q", code, stderr.String())
	}
	want := []string{"check latest DEV-1 ", "merge latest DEV-1 unconfirmed", "check latest DEV-1 ", "merge latest DEV-1 by naresh stop running true"}
	if !slices.Equal(b.seen(), want) {
		t.Errorf("API calls = %q, want %q", b.seen(), want)
	}
	if !strings.Contains(stdout.String(), "stopping its CI fix round 1 first") {
		t.Errorf("stdout %q does not ask to confirm stopping the round", stdout.String())
	}
}
