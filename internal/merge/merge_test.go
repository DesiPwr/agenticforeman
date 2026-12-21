package merge

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

type fakeHost struct {
	pulls   map[int]github.Pull
	reviews map[int]github.Approval
	// decisions are GitHub's review decisions; one not in it has none, as
	// on a repo whose rules require no review.
	decisions map[int]string
	checks    map[string]github.Checks
	merged    []string // "pr method sha"
	mergeErr  error
	// tips are each branch's tip, and behind how many commits of a tip a
	// head lacks, keyed "tip...head"; one not in it lacks none.
	tips   map[string]string
	behind map[string]int
}

func (f *fakeHost) BranchHead(_ context.Context, branch string) (string, error) {
	t, ok := f.tips[branch]
	if !ok {
		return "", fmt.Errorf("branch %s: %w", branch, github.ErrNotFound)
	}
	return t, nil
}

func (f *fakeHost) Behind(_ context.Context, base, head string) (int, error) {
	return f.behind[base+"..."+head], nil
}

func (f *fakeHost) Pull(_ context.Context, n int) (github.Pull, error) {
	p, ok := f.pulls[n]
	if !ok {
		return github.Pull{}, fmt.Errorf("pull %d: %w", n, github.ErrNotFound)
	}
	return p, nil
}

func (f *fakeHost) Reviews(_ context.Context, n int) (github.Approval, error) {
	return f.reviews[n], nil
}

func (f *fakeHost) ReviewDecision(_ context.Context, n int) (string, error) {
	return f.decisions[n], nil
}

func (f *fakeHost) Checks(_ context.Context, sha string) (github.Checks, error) {
	return f.checks[sha], nil
}

func (f *fakeHost) BaseChecks(ctx context.Context, sha string) (github.Checks, error) {
	return f.Checks(ctx, sha)
}

func (f *fakeHost) Merge(_ context.Context, n int, method, sha, subject string) (string, error) {
	if f.mergeErr != nil {
		return "", f.mergeErr
	}
	f.merged = append(f.merged, strings.TrimSpace(fmt.Sprintf("%d %s %s %s", n, method, sha, subject)))
	p := f.pulls[n]
	p.State, p.MergeCommit = github.Merged, "m"+sha
	f.pulls[n] = p
	return "m" + sha, nil
}

type fakeTickets map[string]store.Ticket

func (f fakeTickets) GetTicket(_ context.Context, _ int64, key string) (store.Ticket, error) {
	t, ok := f[key]
	if !ok {
		return store.Ticket{}, fmt.Errorf("ticket %s: %w", key, store.ErrNotFound)
	}
	return t, nil
}

var green = github.Checks{Total: 2}

func approvedBy(who string) github.Approval { return github.Approval{Approvers: []string{who}} }

// world is a consumer DEV-2 (PR 2) of surface api, which DEV-1 (PR 1)
// produces; everything is approved and green unless a case changes it.
func world() (*fakeHost, fakeTickets, plan.Plan) {
	h := &fakeHost{
		pulls: map[int]github.Pull{
			1: {Number: 1, State: github.Merged, HeadSHA: "p1", MergeCommit: "mp1"},
			2: {Number: 2, State: github.Open, HeadSHA: "c2", URL: "u2", BaseRef: "main"},
		},
		reviews:   map[int]github.Approval{2: approvedBy("ci")},
		decisions: map[int]string{},
		checks:    map[string]github.Checks{"c2": green, "t1": green},
		tips:      map[string]string{"main": "t1"},
		behind:    map[string]int{},
	}
	tk := fakeTickets{
		"DEV-1": {Key: "DEV-1", State: "done", PR: 1},
		"DEV-2": {Key: "DEV-2", State: "review", PR: 2},
	}
	p := plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"api"}},
		{Key: "DEV-2", Consumes: []string{"api"}},
	}, nil)
	return h, tk, p
}

func TestMergeWhenEverythingHolds(t *testing.T) {
	h, tk, p := world()
	m := New(h, tk, PlanProducers(p), nil)
	res, err := m.Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if !reflect.DeepEqual(res, Result{PR: 2, Commit: "mc2", URL: "u2"}) {
		t.Errorf("Result = %+v", res)
	}
	if !slices.Equal(h.merged, []string{"2 squash c2"}) {
		t.Errorf("merges = %q, want PR 2 squashed at the head that was checked", h.merged)
	}
}

// A repo whose rules require no review gives no review decision, so a
// green pull request with no approval merges.
func TestMergeWithNoApprovalWhereNoneIsRequired(t *testing.T) {
	h, tk, p := world()
	h.reviews[2] = github.Approval{}
	if _, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash); err != nil {
		t.Fatalf("Merge: %v; the repo requires no review", err)
	}
}

func TestMergeAsGivesGitHubTheSubject(t *testing.T) {
	h, tk, p := world()
	m := New(h, tk, PlanProducers(p), nil)
	if _, err := m.MergeAs(context.Background(), 7, "DEV-2", github.MethodSquash, "feat(api): use it (DEV-2)"); err != nil {
		t.Fatalf("MergeAs: %v", err)
	}
	if !slices.Equal(h.merged, []string{"2 squash c2 feat(api): use it (DEV-2)"}) {
		t.Errorf("merges = %q, want PR 2 squashed with the conventions' subject", h.merged)
	}
}

func TestMergeRefusals(t *testing.T) {
	tests := []struct {
		name   string
		change func(h *fakeHost, tk fakeTickets)
		want   string
	}{
		{name: "not approved where review is required", want: "not approved",
			change: func(h *fakeHost, _ fakeTickets) { h.reviews[2], h.decisions[2] = github.Approval{}, ReviewRequired }},
		{name: "branch rules want another review", want: "its branch rules want more reviews",
			change: func(h *fakeHost, _ fakeTickets) { h.decisions[2] = ReviewRequired }},
		{name: "GitHub says changes requested", want: "changes requested",
			change: func(h *fakeHost, _ fakeTickets) { h.decisions[2] = ChangesRequested }},
		{name: "changes requested", want: "changes requested by bob",
			change: func(h *fakeHost, _ fakeTickets) {
				h.reviews[2] = github.Approval{Approvers: []string{"ci"}, ChangesRequested: []string{"bob"}}
			}},
		{name: "checks running", want: "1 of 2 checks still running",
			change: func(h *fakeHost, _ fakeTickets) { h.checks["c2"] = github.Checks{Total: 2, Pending: 1} }},
		{name: "checks failed", want: "checks failed: lint",
			change: func(h *fakeHost, _ fakeTickets) { h.checks["c2"] = github.Checks{Total: 2, Failing: []string{"lint"}} }},
		{name: "no checks ran", want: "no checks have run",
			change: func(h *fakeHost, _ fakeTickets) { h.checks["c2"] = github.Checks{} }},
		// The refusal names the producer's pull request as GitHub has it
		//.
		{name: "producer still open", want: "DEV-1 produces api and has not merged (#1 open on GitHub)",
			change: func(h *fakeHost, tk fakeTickets) {
				tk["DEV-1"] = store.Ticket{Key: "DEV-1", State: "review", PR: 1}
				h.pulls[1] = github.Pull{Number: 1, State: github.Open, HeadSHA: "p1"}
			}},
		{name: "producer never built", want: "DEV-1 produces api and has not merged",
			change: func(_ *fakeHost, tk fakeTickets) { delete(tk, "DEV-1") }},
		{name: "already merged", want: "already merged",
			change: func(h *fakeHost, _ fakeTickets) { h.pulls[2] = github.Pull{Number: 2, State: github.Merged} }},
		{name: "closed", want: "closed without merging",
			change: func(h *fakeHost, _ fakeTickets) { h.pulls[2] = github.Pull{Number: 2, State: github.Closed} }},
		// GitHub refuses to merge a draft (HTTP 405), so afm never asks it
		// to.
		{name: "still a draft", want: DraftWait,
			change: func(h *fakeHost, _ fakeTickets) { p := h.pulls[2]; p.Draft = true; h.pulls[2] = p }},
		{name: "no pull request", want: "has no pull request",
			change: func(_ *fakeHost, tk fakeTickets) { tk["DEV-2"] = store.Ticket{Key: "DEV-2", State: "building"} }},
		// Green on the base it was cut from, but another merge moved the
		// base since.
		{name: "green only on an older base", want: "its CI ran before main moved on by 1 commit",
			change: func(h *fakeHost, _ fakeTickets) { h.tips["main"], h.behind["t2...c2"] = "t2", 1 }},
		// Green only on an older base than the red tip: it may be what
		// makes main worse.
		{name: "the base is red", want: "main is red: CI failed on t1 (integration)",
			change: func(h *fakeHost, _ fakeTickets) {
				h.checks["t1"] = github.Checks{Total: 2, Failing: []string{"integration"}}
				h.behind["t1...c2"] = 1
			}},
		{name: "the base cannot be read", want: "branch main",
			change: func(h *fakeHost, _ fakeTickets) { delete(h.tips, "main") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, tk, p := world()
			tt.change(h, tk)
			_, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
			if !strings.Contains(fmt.Sprint(err), tt.want) || (tt.name != "the base cannot be read" && !errors.Is(err, ErrRefused)) {
				t.Errorf("err = %v, want ErrRefused saying %q", err, tt.want)
			}
			if len(h.merged) != 0 {
				t.Errorf("merged %q despite the refusal", h.merged)
			}
		})
	}
}

// Only a pull request GitHub reads as merged is refused as already merged,
// and that refusal says so to the caller, which may have merged it itself
// in an earlier call. A conflict with the base is named as one.
func TestAlreadyMergedOnlyWhenGitHubSaysSo(t *testing.T) {
	h, tk, p := world()
	h.pulls[2] = github.Pull{Number: 2, State: github.Merged, MergeCommit: "mc2"}
	_, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
	if !errors.Is(err, ErrAlreadyMerged) || !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrAlreadyMerged and ErrRefused", err)
	}

	h, tk, p = world()
	h.mergeErr = fmt.Errorf("merge pull request 2: %w: HTTP 405: Pull Request is not mergeable", github.ErrMergeRefused)
	_, err = New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
	if errors.Is(err, ErrAlreadyMerged) || !errors.Is(err, ErrRefused) {
		t.Fatalf("GitHub refusing an open pull request: err = %v, want a refusal that is not already merged", err)
	}

	h, tk, p = world()
	h.pulls[2] = github.Pull{Number: 2, State: github.Open, HeadSHA: "c2", URL: "u2", BaseRef: "main", MergeState: "dirty"}
	_, err = New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
	if !errors.Is(err, ErrRefused) || !strings.Contains(fmt.Sprint(err), "conflicts with its base") || len(h.merged) != 0 {
		t.Fatalf("err = %v, merged %q; want a refusal naming the conflict", err, h.merged)
	}
}

// mergedMeanwhileHost refuses the merge as GitHub does a pull request that
// merged after afm read it open: another call's merge got there first.
type mergedMeanwhileHost struct{ *fakeHost }

func (h mergedMeanwhileHost) Merge(_ context.Context, n int, _, sha, _ string) (string, error) {
	p := h.pulls[n]
	p.State, p.MergeCommit = github.Merged, "m"+sha
	h.pulls[n] = p
	return "", fmt.Errorf("merge pull request %d: %w: HTTP 405: Pull Request is not mergeable", n, github.ErrMergeRefused)
}

func TestARefusalOfAPullRequestMergedMeanwhileIsAlreadyMerged(t *testing.T) {
	h, tk, p := world()
	_, err := New(mergedMeanwhileHost{h}, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
	if !errors.Is(err, ErrAlreadyMerged) || !strings.Contains(fmt.Sprint(err), "already merged") {
		t.Fatalf("err = %v, want ErrAlreadyMerged", err)
	}
}

func TestProducerMergedOnGitHubButNotYetRecorded(t *testing.T) {
	h, tk, p := world()
	tk["DEV-1"] = store.Ticket{Key: "DEV-1", State: "review", PR: 1} // the run has not polled yet
	if _, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash); err != nil {
		t.Fatalf("Merge: %v; the producer's pull request is merged on GitHub", err)
	}
}

// A producer dropped from the run will never write its contract, so its
// consumer merges without it, with or without a pull request.
func TestADroppedProducerHoldsNoConsumer(t *testing.T) {
	for _, pr := range []int{0, 1} {
		h, tk, p := world()
		tk["DEV-1"] = store.Ticket{Key: "DEV-1", State: "dropped", PR: pr}
		h.pulls[1] = github.Pull{Number: 1, State: github.Open, HeadSHA: "p1"}
		if _, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash); err != nil {
			t.Errorf("Merge with DEV-1 dropped, PR %d: %v", pr, err)
		}
	}
}

func TestMergeErrorsAreReturned(t *testing.T) {
	h, tk, p := world()
	h.mergeErr = errors.New("HTTP 409: Head branch was modified")
	_, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
	if err == nil || !strings.Contains(err.Error(), "Head branch was modified") {
		t.Errorf("err = %v, want GitHub's refusal", err)
	}
	if _, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-9", github.MethodSquash); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown ticket err = %v, want ErrNotFound", err)
	}
}

// doneIn is a tracker in which the keys given are done.
func doneIn(keys ...string) Done {
	return func(_ context.Context, key string) (bool, error) { return slices.Contains(keys, key), nil }
}

// A producer built and merged before this run is not among the run's
// tickets, but the tracker has it done.
func TestProducerDoneInTheTrackerOutsideTheRun(t *testing.T) {
	h, tk, p := world()
	delete(tk, "DEV-1")
	if _, err := New(h, tk, PlanProducers(p), doneIn("DEV-1")).Merge(context.Background(), 7, "DEV-2", github.MethodSquash); err != nil {
		t.Fatalf("Merge: %v; the producer is done in the tracker", err)
	}

	h, tk, p = world()
	delete(tk, "DEV-1")
	_, err := New(h, tk, PlanProducers(p), doneIn("DEV-5")).Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "DEV-1 produces api and has not merged") {
		t.Errorf("producer not done: err = %v, want a refusal naming it", err)
	}

	// A producer in the run with no pull request of its own, resumed there
	// after another run merged it, is asked about as one not built in the
	// run.
	h, tk, p = world()
	tk["DEV-1"] = store.Ticket{Key: "DEV-1", State: "resumed"}
	if _, err := New(h, tk, PlanProducers(p), doneIn("DEV-1")).Merge(context.Background(), 7, "DEV-2", github.MethodSquash); err != nil {
		t.Fatalf("Merge: %v; the producer has no pull request in the run and is done elsewhere", err)
	}

	// The caller's read of where the producer's pull request stands goes
	// into the refusal.
	h, tk, p = world()
	delete(tk, "DEV-1")
	state := func(context.Context, string) string { return "#1 open on GitHub" }
	_, err = New(h, tk, PlanProducers(p), doneIn("DEV-5")).WithPRState(state).Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "DEV-1 produces api and has not merged (#1 open on GitHub)") {
		t.Errorf("producer not done, its pull request read: err = %v, want a refusal naming its state", err)
	}

	h, tk, p = world()
	delete(tk, "DEV-1")
	broken := func(context.Context, string) (bool, error) { return false, errors.New("tracker down") }
	_, err = New(h, tk, PlanProducers(p), broken).Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
	if err == nil || errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "tracker down") {
		t.Errorf("tracker failing: err = %v, want its error, not a refusal", err)
	}
	if len(h.merged) != 0 {
		t.Errorf("merged %q without knowing the producer is done", h.merged)
	}
}

// shutdownHost cancels the caller's context as GitHub merges, as afm serve
// shutting down does, and fails any call made with a context already ended.
type shutdownHost struct {
	*fakeHost
	cancel context.CancelFunc
}

func (s shutdownHost) Pull(ctx context.Context, n int) (github.Pull, error) {
	if err := ctx.Err(); err != nil {
		return github.Pull{}, fmt.Errorf("pull %d: %w", n, err)
	}
	return s.fakeHost.Pull(ctx, n)
}

func (s shutdownHost) Merge(ctx context.Context, n int, method, sha, subject string) (string, error) {
	s.cancel()
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("merge %d: %w", n, err)
	}
	return s.fakeHost.Merge(ctx, n, method, sha, subject)
}

func TestAMergeInFlightFinishesAndIsReadBack(t *testing.T) {
	h, tk, p := world()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, err := New(shutdownHost{fakeHost: h, cancel: cancel}, tk, PlanProducers(p), nil).Merge(ctx, 7, "DEV-2", github.MethodSquash)
	if err != nil {
		t.Fatalf("Merge: %v; a merge sent to GitHub must finish and be read back", err)
	}
	if res.Commit != "mc2" {
		t.Errorf("Result = %+v, want the merge commit read back", res)
	}
}

// hungHost's merge never answers; only its context ending stops it, as gh
// killed by its context does.
type hungHost struct {
	*fakeHost
	cancel context.CancelFunc
}

func (h hungHost) Merge(ctx context.Context, _ int, _, _, _ string) (string, error) {
	h.cancel()
	<-ctx.Done()
	return "", errors.New("gh api: signal: killed")
}

func TestAMergeThatHangsIsAbandonedAtTheLimitAsUnknown(t *testing.T) {
	h, tk, p := world()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const limit = 200 * time.Millisecond
	m := New(hungHost{fakeHost: h, cancel: cancel}, tk, PlanProducers(p), nil).WithLimit(limit)
	done := make(chan error, 1)
	go func() {
		_, err := m.Merge(ctx, 7, "DEV-2", github.MethodSquash)
		done <- err
	}()
	var err error
	select {
	case err = <-done:
	case <-time.After(limit + 5*time.Second):
		t.Fatal("Merge is still waiting for a gh call that never returns")
	}
	if !errors.Is(err, ErrUnknown) {
		t.Fatalf("Merge = %v, want ErrUnknown", err)
	}
	for _, want := range []string{"DEV-2", "check pull request #2", "u2"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

// timeoutHost's gh calls time out on their own, well inside the merge's
// limit, as the GitHub client's per-call timeout does: the merge call, or
// the read-back after a merge GitHub did.
type timeoutHost struct {
	*fakeHost
	readBack bool // the merge goes through and the read-back times out
	merged   bool
}

var errCallTimedOut = errors.New("gh api: timed out after 50ms: signal: killed")

func (h *timeoutHost) Merge(ctx context.Context, n int, method, sha, subject string) (string, error) {
	if !h.readBack {
		return "", errCallTimedOut
	}
	h.merged = true
	return h.fakeHost.Merge(ctx, n, method, sha, subject)
}

func (h *timeoutHost) Pull(ctx context.Context, n int) (github.Pull, error) {
	if h.merged {
		return github.Pull{}, errCallTimedOut
	}
	return h.fakeHost.Pull(ctx, n)
}

func TestAGHCallTimingOutAfterTheMergeIsAskedForIsUnknown(t *testing.T) {
	for name, readBack := range map[string]bool{"merge call": false, "read-back": true} {
		t.Run(name, func(t *testing.T) {
			h, tk, p := world()
			_, err := New(&timeoutHost{fakeHost: h, readBack: readBack}, tk, PlanProducers(p), nil).
				Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
			if !errors.Is(err, ErrUnknown) || !errors.Is(err, errCallTimedOut) {
				t.Fatalf("Merge = %v, want ErrUnknown wrapping the timeout", err)
			}
			for _, want := range []string{"check pull request #2", "u2"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
		})
	}
}

func TestPlanProducers(t *testing.T) {
	p := plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"api", "db"}},
		{Key: "DEV-3", Produces: []string{"db"}},
		{Key: "DEV-2", Consumes: []string{"api", "db"}, DependsOn: []string{"DEV-5"}},
		{Key: "DEV-4", Produces: []string{"ui"}, Consumes: []string{"ui"}},
	}, nil)
	got := PlanProducers(p)("DEV-2")
	want := []Producer{{Key: "DEV-1", Surface: "api"}, {Key: "DEV-1", Surface: "db"}, {Key: "DEV-3", Surface: "db"}, {Key: "DEV-5"}}
	if !slices.Equal(got, want) {
		t.Errorf("producers of DEV-2 = %+v, want %+v", got, want)
	}
	if got := PlanProducers(p)("DEV-4"); len(got) != 0 {
		t.Errorf("a ticket does not wait for itself: %+v", got)
	}
	if got := PlanProducers(p)("DEV-9"); len(got) != 0 {
		t.Errorf("unplanned ticket producers = %+v, want none", got)
	}
}

// An operator's release of DEV-2's wait on DEV-1's contracts drops DEV-1
// from its producers, and keeps the others.
func TestPlanProducersLeaveOutAReleasedContractWait(t *testing.T) {
	p := plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"api"}},
		{Key: "DEV-3", Produces: []string{"db"}},
		{Key: "DEV-2", Consumes: []string{"api", "db"}},
	}, nil)
	released, err := p.WithContractRelease(plan.ContractRelease{Ticket: "DEV-2", Writer: "DEV-1", Why: "it only adds files"})
	if err != nil {
		t.Fatal(err)
	}
	got := PlanProducers(released)("DEV-2")
	if want := []Producer{{Key: "DEV-3", Surface: "db"}}; !slices.Equal(got, want) {
		t.Errorf("producers of DEV-2 = %+v, want %+v", got, want)
	}
}

// A web ticket consuming the API repo's contract, named repo:name, merges
// after the API ticket producing it; a same-named surface of its own repo
// is not that one.
func TestPlanProducersFindAnotherReposProducer(t *testing.T) {
	surfaces := []plan.Surface{{Repo: "o/api", Name: "invoice-api", Paths: []string{"api/"}}, {Repo: "o/web", Name: "invoice-api", Paths: []string{"web/"}}}
	p := plan.Derive(surfaces, []plan.Ticket{
		{Key: "A-1", Repo: "o/api", Produces: []string{"invoice-api"}},
		{Key: "W-2", Repo: "o/web", Produces: []string{"invoice-api"}},
		{Key: "W-1", Repo: "o/web", Consumes: []string{"o/api:invoice-api"}},
	}, nil)
	got := PlanProducers(p)("W-1")
	want := []Producer{{Key: "A-1", Surface: "o/api:invoice-api"}}
	if !slices.Equal(got, want) {
		t.Errorf("producers of W-1 = %+v, want %+v", got, want)
	}
}

// cycleWorld is DEV-1 and DEV-2 each using the contract the other writes,
// both open and approved.
func cycleWorld() (*fakeHost, fakeTickets, plan.Plan) {
	h, tk, _ := world()
	h.pulls[1] = github.Pull{Number: 1, State: github.Open, HeadSHA: "p1", URL: "u1", BaseRef: "main"}
	h.reviews[1], h.checks["p1"] = approvedBy("ci"), green
	tk["DEV-1"] = store.Ticket{Key: "DEV-1", State: "review", PR: 1}
	p := plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"statement"}, Consumes: []string{"chargeback"}},
		{Key: "DEV-2", Produces: []string{"chargeback"}, Consumes: []string{"statement"}},
	}, nil)
	return h, tk, p
}

// A merger that may merge behind the base merges a green pull request
// that merges cleanly, saying how far behind it was; one in conflict, one
// GitHub says must be brought up to date are still refused. One
// of a contract cycle merges behind too: on_conflict never brings a clean
// branch up to date, so waiting for CI on the base's tip held the cycle
// for good.
func TestMayLagMergesACleanPullRequestBehindItsBase(t *testing.T) {
	ctx := context.Background()
	h, tk, p := world()
	h.tips["main"], h.behind["t2...c2"] = "t2", 2
	res, err := New(h, tk, PlanProducers(p), nil).WithMayLag(true).Merge(ctx, 7, "DEV-2", github.MethodSquash)
	if err != nil {
		t.Fatalf("Merge behind a base it may lag: %v", err)
	}
	if res.Behind != 2 || !slices.Equal(h.merged, []string{"2 squash c2"}) {
		t.Errorf("Result = %+v, merges %q; want PR 2 merged 2 behind", res, h.merged)
	}

	for _, state := range []string{"dirty", "behind"} {
		h, tk, p = world()
		h.tips["main"], h.behind["t2...c2"] = "t2", 1
		pr := h.pulls[2]
		pr.MergeState = state
		h.pulls[2] = pr
		_, err = New(h, tk, PlanProducers(p), nil).WithMayLag(true).Merge(ctx, 7, "DEV-2", github.MethodSquash)
		if !errors.Is(err, ErrBehind) || len(h.merged) != 0 {
			t.Errorf("merge state %s: err = %v, merges %q; want ErrBehind and no merge", state, err, h.merged)
		}
	}

	h, tk, p = cycleWorld()
	h.tips["main"], h.behind["t2...c2"] = "t2", 2
	res, err = New(h, tk, PlanProducers(p), nil).WithMayLag(true).Merge(ctx, 7, "DEV-2", github.MethodSquash)
	if err != nil || res.Behind != 2 {
		t.Errorf("a contract cycle behind its base: Result = %+v, err = %v; want it merged 2 behind", res, err)
	}
}

// In a contract cycle, a pull request green on the current base tip
// cannot depend on code the other has not merged, so its unmerged producer
// does not refuse it; one green only on an older base is refused.
// So does a producer the tracker says the consumer blocks: it can never
// merge first, and afm started the consumer ahead of its contract
// , so the contract's merge order gives way. A producer
// that is only a blocker still refuses it.
func TestAContractCycleMergesThePullRequestGreenOnTheBase(t *testing.T) {
	h, tk, p := cycleWorld()
	if _, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash); err != nil {
		t.Fatalf("Merge: %v; DEV-2 is green on main's tip, so DEV-1's contract cannot be missing from it", err)
	}

	h, tk, p = cycleWorld()
	h.tips["main"], h.behind["t2...c2"] = "t2", 1
	_, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
	if !errors.Is(err, ErrBehind) {
		t.Errorf("green only on an older base: err = %v, want ErrBehind", err)
	}

	h, tk, _ = cycleWorld()
	blocked := plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"statement"}, DependsOn: []string{"DEV-2"}},
		{Key: "DEV-2", Consumes: []string{"statement"}},
	}, nil)
	if _, err = New(h, tk, PlanProducers(blocked), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash); err != nil {
		t.Errorf("a contract wait against a blocker: %v; DEV-1 waits for DEV-2 to merge, so DEV-2 goes first", err)
	}

	h, tk, _ = cycleWorld()
	onlyBlocker := plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-1"},
		{Key: "DEV-2", DependsOn: []string{"DEV-1"}},
	}, nil)
	_, err = New(h, tk, PlanProducers(onlyBlocker), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "DEV-1 blocks it and has not merged") {
		t.Errorf("a blocker: err = %v, want a refusal naming DEV-1", err)
	}
	if len(h.merged) != 0 {
		t.Errorf("merged %q, want nothing merged before its blocker", h.merged)
	}
}

// lagHost is GitHub just after a merge: the pull request reads open for
// its first `lag` reads after the merge, as GitHub's state catches up.
type lagHost struct {
	*fakeHost
	lag    int
	merged bool
}

func (l *lagHost) Merge(ctx context.Context, n int, method, sha, subject string) (string, error) {
	l.merged = true
	return l.fakeHost.Merge(ctx, n, method, sha, subject)
}

func (l *lagHost) Pull(ctx context.Context, n int) (github.Pull, error) {
	p, err := l.fakeHost.Pull(ctx, n)
	if err != nil || !l.merged || l.lag == 0 {
		return p, err
	}
	l.lag--
	p.State, p.MergeCommit = github.Open, ""
	return p, nil
}

// GitHub's pull request state lags a merge it accepted, so afm reads it
// back for a short while before calling it unmerged.
func TestAMergeGitHubIsSlowToShowIsReadBackUntilItShows(t *testing.T) {
	cases := []struct {
		name    string
		lag     int
		wantErr string
	}{
		{name: "merged at once", lag: 0},
		{name: "merged on the second read", lag: 1},
		{name: "merged on the fourth read", lag: 3},
		{name: "never shows merged", lag: 1000, wantErr: "GitHub accepted the merge but pull request 2 still reads OPEN after"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, tk, p := world()
			m := New(&lagHost{fakeHost: h, lag: tc.lag}, tk, PlanProducers(p), nil).withReadBack(5, time.Millisecond)
			res, err := m.Merge(context.Background(), 7, "DEV-2", github.MethodSquash)
			if tc.wantErr != "" {
				// GitHub took the merge: its outcome is unknown, never a
				// refusal.
				if !errors.Is(err, ErrUnknown) || errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want ErrUnknown, not ErrRefused, containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Merge: %v", err)
			}
			if !reflect.DeepEqual(res, Result{PR: 2, Commit: "mc2", URL: "u2"}) {
				t.Errorf("Result = %+v", res)
			}
		})
	}
}
