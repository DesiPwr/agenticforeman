package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

type stubHost struct {
	pulls  map[int]github.Pull
	merged []int
}

func (h *stubHost) Pull(_ context.Context, n int) (github.Pull, error) { return h.pulls[n], nil }
func (h *stubHost) Reviews(context.Context, int) (github.Approval, error) {
	return github.Approval{Approvers: []string{"ci"}}, nil
}
func (h *stubHost) ReviewDecision(context.Context, int) (string, error) { return "", nil }
func (h *stubHost) Checks(context.Context, string) (github.Checks, error) {
	return github.Checks{Total: 1}, nil
}
func (h *stubHost) BaseChecks(ctx context.Context, sha string) (github.Checks, error) {
	return h.Checks(ctx, sha)
}
func (h *stubHost) Merge(_ context.Context, n int, _, sha, _ string) (string, error) {
	h.merged = append(h.merged, n)
	h.pulls[n] = github.Pull{Number: n, State: github.Merged, MergeCommit: "m" + sha, URL: h.pulls[n].URL}
	return "m" + sha, nil
}

// Its pull requests name no base, so the base is never read.
func (h *stubHost) BranchHead(context.Context, string) (string, error)  { return "", nil }
func (h *stubHost) Behind(context.Context, string, string) (int, error) { return 0, nil }

// mergeRun records a run of o/r whose plan has DEV-2 consuming what DEV-1
// produces, both with open pull requests.
func mergeRun(t *testing.T) *store.Store {
	t.Helper()
	st, _ := openAppStore(t)
	addMergeRun(t, st, "o/r")
	return st
}

// addMergeRun records mergeRun's run in repo, in st.
func addMergeRun(t *testing.T, st *store.Store, repo string) {
	t.Helper()
	ctx := context.Background()
	r, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "n", State: "running", Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"api"}}, {Key: "DEV-2", Consumes: []string{"api"}},
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SavePlan(ctx, r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	for _, tk := range []store.Ticket{{Key: "DEV-1", State: "review", PR: 1}, {Key: "DEV-2", State: "review", PR: 2}} {
		tk.RunID = r.ID
		if err := st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
}

func openPulls() *stubHost {
	return &stubHost{pulls: map[int]github.Pull{
		1: {Number: 1, State: github.Open, HeadSHA: "a", URL: "u1"},
		2: {Number: 2, State: github.Open, HeadSHA: "b", URL: "u2"},
	}}
}

// mergeIn merges key in the newest run of repo with a pull request for it.
func mergeIn(ctx context.Context, st *store.Store, h merge.Host, repo, key string) (merge.Result, error) {
	r, err := runWithPR(ctx, st, repo, key)
	if err != nil {
		return merge.Result{}, err
	}
	return mergeTicket(ctx, st, h, outsideProducers{}, r, key, "squash", "", 0, false, nil)
}

func TestMergeTicketFollowsThePlansOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := mergeRun(t)
	h := openPulls()
	_, err := mergeIn(ctx, st, h, "o/r", "DEV-2")
	if !errors.Is(err, merge.ErrRefused) || !strings.Contains(err.Error(), "DEV-1 produces api") {
		t.Fatalf("consumer first: err = %v, want a refusal naming its producer", err)
	}
	if _, err := mergeIn(ctx, st, h, "o/r", "DEV-1"); err != nil {
		t.Fatalf("producer: %v", err)
	}
	res, err := mergeIn(ctx, st, h, "o/r", "DEV-2")
	if err != nil {
		t.Fatalf("consumer after its producer: %v", err)
	}
	if !slices.Equal(h.merged, []int{1, 2}) {
		t.Errorf("merged %v, want 1 then 2", h.merged)
	}
	if !reflect.DeepEqual(res, merge.Result{PR: 2, Commit: "mb", URL: "u2"}) {
		t.Errorf("result = %+v", res)
	}
}

// The newest run may be another repository's, with a ticket of the same key
// and a pull request of the same number, or a run only planned so far.
// Neither may be the run merged.
func TestMergeTicketPicksTheRunOfTheNamedRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := mergeRun(t)
	addMergeRun(t, st, "other/repo")
	if _, err := st.CreateRun(ctx, store.Run{Epic: "Q", StartedBy: "n", State: store.RunPlanned, Repo: "o/r"}); err != nil {
		t.Fatal(err)
	}
	h := openPulls()
	if _, err := mergeIn(ctx, st, h, "o/r", "DEV-1"); err != nil {
		t.Fatalf("merge in o/r: %v", err)
	}
	if !slices.Equal(h.merged, []int{1}) {
		t.Errorf("merged %v, want PR 1", h.merged)
	}

	h = openPulls()
	_, err := mergeIn(ctx, st, h, "third/repo", "DEV-1")
	if !errors.Is(err, store.ErrNotFound) || !strings.Contains(err.Error(), "third/repo") {
		t.Errorf("repo with no run: err = %v, want ErrNotFound naming the repo", err)
	}
	_, err = mergeIn(ctx, st, h, "o/r", "DEV-9")
	if !errors.Is(err, store.ErrNotFound) || !strings.Contains(err.Error(), "DEV-9") {
		t.Errorf("ticket in no run: err = %v, want ErrNotFound naming the ticket", err)
	}
	if len(h.merged) != 0 {
		t.Errorf("merged %v after a refusal", h.merged)
	}
}

func TestRunWithPRInAnyRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := mergeRun(t)
	addMergeRun(t, st, "other/repo")
	r, err := runWithPR(ctx, st, "", "DEV-1")
	if err != nil || r.Repo != "other/repo" {
		t.Errorf("run = %+v, %v; want the newest run with the pull request", r, err)
	}
	if _, err := runWithPR(ctx, st, "", "DEV-9"); !errors.Is(err, store.ErrNotFound) || !strings.Contains(err.Error(), "any repository") {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestEventsReachTheHubStream(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := mergeRun(t)
	r, err := st.LatestRun(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-3", State: "building"}); err != nil {
		t.Fatal(err)
	}
	got, err := watching(st, r.ID)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := []github.Watch{{Key: "DEV-1", PR: 1}, {Key: "DEV-2", PR: 2}}; !slices.Equal(got, want) {
		t.Errorf("watched = %+v, want the tickets in review", got)
	}
	if err := (hubSink{st: st, runID: r.ID}).Emit(ctx, github.Event{Kind: github.EventApproved, Subject: "DEV-1", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	evs, err := st.ListSubjectEvents(ctx, r.ID, "DEV-1", github.EventApproved)
	if err != nil || len(evs) != 1 || evs[0].Body != "b" {
		t.Errorf("events = %+v, %v; want the approval", evs, err)
	}
}

// Each repo of a run is polled for its own tickets' pull requests: two
// repos may each have a pull request 1.
func TestEventsWatchEachRepoOfARun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	r, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "n", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRunRepos(ctx, r.ID, []store.RunRepo{{Repo: "o/r"}, {Repo: "o/web"}}); err != nil {
		t.Fatal(err)
	}
	for _, tk := range []store.Ticket{{Key: "DEV-1", State: "review", PR: 1}, {Key: "DEV-2", Repo: "o/web", State: "review", PR: 1},
		{Key: "DEV-3", Repo: "o/web", State: "building"}} {
		tk.RunID = r.ID
		if err := st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	repos, err := eventRepos(ctx, st, r)
	if err != nil || !slices.Equal(repos, []string{"o/r", "o/web"}) {
		t.Fatalf("event repos = %q, %v; want o/r and o/web", repos, err)
	}
	for repo, want := range map[string][]github.Watch{"o/r": {{Key: "DEV-1", PR: 1}}, "O/Web": {{Key: "DEV-2", PR: 1}}} {
		got, err := watchingIn(st, r, repo)(ctx)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s watched %+v, %v; want %+v", repo, got, err, want)
		}
	}
}

func TestStartEventsStopsBeforeReturning(t *testing.T) {
	t.Parallel()
	st := mergeRun(t)
	gh, err := github.New(github.Config{Repo: "o/r", Bin: filepath.Join(t.TempDir(), "no-gh")})
	if err != nil {
		t.Fatal(err)
	}
	var logged strings.Builder
	stop := startEvents(context.Background(), gh, st, 1, time.Hour, slog.New(slog.NewTextHandler(&logged, nil)))
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(waitLimit):
		t.Fatal("stop did not return")
	}
	if strings.Contains(logged.String(), "level=ERROR") {
		t.Errorf("a stop was logged as a failure: %s", logged.String())
	}
}

// An event source that fails stops reporting the run's pull requests, so
// it must be said, not dropped.
func TestAFailedEventSourceIsLogged(t *testing.T) {
	t.Parallel()
	st := mergeRun(t)
	gh, err := github.New(github.Config{Repo: "o/r", Bin: filepath.Join(t.TempDir(), "no-gh")})
	if err != nil {
		t.Fatal(err)
	}
	var logged strings.Builder
	stop := startEvents(context.Background(), gh, st, 1, 0, slog.New(slog.NewTextHandler(&logged, nil)))
	stop()
	if got := logged.String(); !strings.Contains(got, "level=ERROR") || !strings.Contains(got, "an interval is required") {
		t.Errorf("log = %q, want the event source's failure", got)
	}
}
