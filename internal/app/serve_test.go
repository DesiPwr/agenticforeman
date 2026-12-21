package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fakePRs is GitHub for the backend: every pull request is open, approved
// and green unless a test says otherwise.
type fakePRs struct {
	mu       sync.Mutex
	repo     string
	reviews  []string
	merges   []int
	pulls    map[int]github.Pull
	pullErr  error
	mergeErr error
	approval github.Approval
	onMerge  func() // called as GitHub merges
	hang     bool   // Merge never answers; only its context ending stops it
	// hangReads makes Pull never answer, as an unreachable GitHub; only
	// its context ending stops it.
	hangReads bool
	// checks are each head's checks; a head not in it is green.
	checks map[string]github.Checks
	// subjects are the merge commit titles merges were asked for, as
	// "#n subject".
	subjects []string
	// refuse makes GitHub refuse to merge these pull requests.
	refuse map[int]bool
	// methods are the repo's merge methods; zero allows every one.
	methods *github.MergeMethods
	// files are each pull request's changed files, owners the repo's
	// CODEOWNERS (none when empty), and asked the reviewer requests made.
	files  map[int][]string
	owners string
	// commits are each pull request's commit subjects.
	commits map[int][]string
	asked   []string
	// decisions are GitHub's review decisions by pull request; one not in
	// it has none (its rules require no review).
	decisions map[int]string
	// tips are each base branch's tip, and contains the base commits each
	// head holds: a head lacks every tip not listed for it. A merge moves
	// its base's tip to the merge commit. updates are the branch updates
	// asked for, as "#n at head".
	tips     map[string]string
	contains map[string][]string
	updates  []string
	// readied and drafted are the pull requests marked ready for review
	// and converted to drafts, in order; noDrafts makes the repo one
	// without drafts.
	readied  []int
	drafted  []int
	noDrafts bool
	// readyErr, when set, is GitHub refusing to mark a draft ready.
	readyErr error
	// logs are each commit's failed checks with their logs' ends.
	logs map[string][]github.FailedCheck
	// reruns are the Actions jobs asked to run again, in order.
	reruns []int64
	// queues are the base branches with a merge queue.
	queues map[string]bool
	// strict are the base branches whose rules require an up-to-date head,
	// and strictErr fails reading them.
	strict    map[string]bool
	strictErr error
}

func (f *fakePRs) MergeQueue(_ context.Context, branch string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.queues[branch], nil
}

func (f *fakePRs) StrictChecks(_ context.Context, branch string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.strict[branch], f.strictErr
}

func (f *fakePRs) FailedLogs(_ context.Context, sha string) ([]github.FailedCheck, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.logs[sha], nil
}

func (f *fakePRs) Rerun(_ context.Context, jobID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reruns = append(f.reruns, jobID)
	return nil
}

func (f *fakePRs) BranchHead(_ context.Context, branch string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.tips[branch]; ok || f.tips == nil {
		return t, nil
	}
	return "", fmt.Errorf("branch %s: %w", branch, github.ErrNotFound)
}

// Behind with no tips set holds every head up to date.
func (f *fakePRs) Behind(_ context.Context, base, head string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tips == nil || slices.Contains(f.contains[head], base) {
		return 0, nil
	}
	return 1, nil
}

func (f *fakePRs) UpdateBranch(_ context.Context, n int, head string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, fmt.Sprintf("#%d at %s", n, head))
	return nil
}

func (f *fakePRs) updatesOf() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.updates)
}

// set changes GitHub's answers under its lock, as a test does while afm
// may be reading.
func (f *fakePRs) set(change func(f *fakePRs)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakePRs) MarkReady(_ context.Context, n int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readyErr != nil {
		return f.readyErr
	}
	f.readied = append(f.readied, n)
	if p, ok := f.pulls[n]; ok {
		p.Draft, p.MergeState = false, "blocked"
		f.pulls[n] = p
	}
	return nil
}

func (f *fakePRs) MarkDraft(_ context.Context, n int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noDrafts {
		return fmt.Errorf("convert pull request %d to a draft: %w", n, github.ErrNoDrafts)
	}
	f.drafted = append(f.drafted, n)
	if p, ok := f.pulls[n]; ok {
		p.Draft, p.MergeState = true, "draft"
		f.pulls[n] = p
	}
	return nil
}

// marks are the pull requests marked ready and converted to drafts so far.
func (f *fakePRs) marks() (readied, drafted []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.readied), slices.Clone(f.drafted)
}

func (f *fakePRs) setDecision(n int, d string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.decisions == nil {
		f.decisions = map[int]string{}
	}
	f.decisions[n] = d
}

func (f *fakePRs) ReviewDecision(_ context.Context, n int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.decisions[n], nil
}

func (f *fakePRs) ChangedFiles(_ context.Context, n int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[n], nil
}

func (f *fakePRs) PullCommits(_ context.Context, n int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.commits[n], nil
}

func (f *fakePRs) CodeOwners(context.Context, string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.owners, f.owners != "", nil
}

func (f *fakePRs) RequestReviewers(_ context.Context, n int, users, teams []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, fmt.Sprintf("#%d users=%s teams=%s", n, strings.Join(users, ","), strings.Join(teams, ",")))
	return nil
}

func (f *fakePRs) askedOf() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

func (f *fakePRs) MergeMethods(context.Context) (github.MergeMethods, error) {
	if f.methods != nil {
		return *f.methods, nil
	}
	return github.MergeMethods{Squash: true, Merge: true, Rebase: true}, nil
}

func newFakePRs() *fakePRs {
	return &fakePRs{pulls: map[int]github.Pull{}, approval: github.Approval{Approvers: []string{"ann"}}}
}

func (f *fakePRs) RequestReview(_ context.Context, n int, reviewer string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reviews = append(f.reviews, fmt.Sprintf("#%d %s", n, reviewer))
	return nil
}

func (f *fakePRs) Pull(ctx context.Context, n int) (github.Pull, error) {
	if err := ctx.Err(); err != nil {
		return github.Pull{}, fmt.Errorf("pull %d: %w", n, err)
	}
	f.mu.Lock()
	hang := f.hangReads
	f.mu.Unlock()
	if hang {
		<-ctx.Done()
		return github.Pull{}, fmt.Errorf("pull %d: %w", n, ctx.Err())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pullErr != nil {
		return github.Pull{}, f.pullErr
	}
	if p, ok := f.pulls[n]; ok {
		return p, nil
	}
	return github.Pull{Number: n, State: github.Open, HeadSHA: fmt.Sprintf("sha%d", n), URL: fmt.Sprintf("u%d", n)}, nil
}

func (f *fakePRs) Reviews(context.Context, int) (github.Approval, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.approval, nil
}

func (f *fakePRs) Checks(_ context.Context, sha string) (github.Checks, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.checks[sha]; ok {
		return c, nil
	}
	return github.Checks{Total: 1}, nil
}

func (f *fakePRs) BaseChecks(ctx context.Context, sha string) (github.Checks, error) {
	return f.Checks(ctx, sha)
}

func (f *fakePRs) Merge(ctx context.Context, n int, method, sha, subject string) (string, error) {
	if f.onMerge != nil {
		f.onMerge()
	}
	if f.hang {
		// As gh killed by its context reports it: the error does not wrap
		// the context's.
		<-ctx.Done()
		return "", errors.New("gh api: signal: killed")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if method != "squash" && (f.methods == nil || !f.methods.Merge || method != "merge") {
		return "", fmt.Errorf("method %s", method)
	}
	if f.mergeErr != nil {
		return "", f.mergeErr
	}
	if f.refuse[n] {
		return "", fmt.Errorf("merge pull request %d: %w: Pull Request is not mergeable", n, github.ErrMergeRefused)
	}
	if f.pulls[n].Draft {
		return "", fmt.Errorf("merge pull request %d: %w: HTTP 405: Pull Request is still a draft", n, github.ErrMergeRefused)
	}
	f.merges = append(f.merges, n)
	if subject != "" {
		f.subjects = append(f.subjects, fmt.Sprintf("#%d %s", n, subject))
	}
	if base := f.pulls[n].BaseRef; base != "" && f.tips != nil {
		f.tips[base] = "m" + sha
	}
	f.pulls[n] = github.Pull{Number: n, State: github.Merged, HeadSHA: sha, MergeCommit: "m" + sha, URL: fmt.Sprintf("u%d", n), BaseRef: f.pulls[n].BaseRef}
	return "m" + sha, nil
}

// fakeEvents records the runs whose GitHub event source was started and
// stopped.
type fakeEvents struct {
	mu      sync.Mutex
	started []int64
	stopped []int64
}

func (f *fakeEvents) source(cli.RunOptions) (eventSource, error) {
	return func(_ context.Context, r store.Run) func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.started = append(f.started, r.ID)
		return func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.stopped = append(f.stopped, r.ID)
		}
	}, nil
}

func (f *fakeEvents) runs() ([]int64, []int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.started), slices.Clone(f.stopped)
}

type fakeReclaimer struct {
	got      api.GCOptions
	removed  bool
	keys     []string
	building map[string]bool // as Reclaim was given it
	err      error           // from Reclaim
}

func (f *fakeReclaimer) Reclaim(_ context.Context, keep time.Duration, building map[string]bool) ([]string, error) {
	f.got.Keep, f.removed, f.building = keep, true, building
	return f.notBuilding(building), f.err
}

func (f *fakeReclaimer) Reclaimable(_ context.Context, keep time.Duration, building map[string]bool) ([]string, error) {
	f.got.Keep = keep
	return f.notBuilding(building), nil
}

func (f *fakeReclaimer) notBuilding(building map[string]bool) []string {
	return slices.DeleteFunc(slices.Clone(f.keys), func(k string) bool { return building[k] })
}

type backendFixture struct {
	b      *backend
	st     *store.Store
	prs    *fakePRs
	gc     *fakeReclaimer
	events *fakeEvents
	run    store.Run
	path   string
}

// savePlan records an approved plan for run r in which DEV-31 consumes what
// DEV-28 produces.
func savePlan(t *testing.T, st *store.Store, r store.Run) {
	t.Helper()
	ctx := context.Background()
	body, err := json.Marshal(plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-28", Produces: []string{"api"}}, {Key: "DEV-31", Consumes: []string{"api"}},
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SavePlan(ctx, r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
}

// errNoTestTracker is what a fixture's trackers answer unless a test gives
// its own.
var errNoTestTracker = errors.New("this test opens no tracker")

func newBackendFixture(t *testing.T) *backendFixture {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	st := seededStore(t, path)
	if _, err := st.CreateRun(ctx, store.Run{Epic: "Old", StartedBy: "n", State: "finished", Repo: "o/old"}); err != nil {
		t.Fatal(err)
	}
	r, err := st.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "n", State: "running", Version: "v0.1.0", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range []store.Ticket{
		{RunID: r.ID, Key: "DEV-28", State: "review", Branch: "afm/dev-28", PR: 8},
		{RunID: r.ID, Key: "DEV-29", State: "building", Branch: "afm/dev-29"},
		{RunID: r.ID, Key: "DEV-30", State: "done", Branch: "afm/dev-30", PR: 9},
		{RunID: r.ID, Key: "DEV-31", State: "review", Branch: "afm/dev-31", PR: 10},
	} {
		if err := st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	savePlan(t, st, r)
	f := &backendFixture{st: st, prs: newFakePRs(), gc: &fakeReclaimer{keys: []string{"DEV-29", "DEV-7"}},
		events: &fakeEvents{}, run: r, path: path}
	// No test runs the real Claude CLI: the server's plan read is 38%.
	usage := &fakeUsage{answers: []usageAnswer{{weekly: 0.38, resets: time.Now().Add(72 * time.Hour)}}}
	f.b = newBackend(st, backendConfig{
		StorePath: path, Version: "v0.2.0",
		Events:    f.events.source,
		PlanUsage: usage.read(time.Now),
		PRs: func(repo string) (pullRequests, error) {
			f.prs.mu.Lock()
			defer f.prs.mu.Unlock()
			f.prs.repo = repo
			return f.prs, nil
		},
		Sandboxes: func(_ context.Context, o api.GCOptions) (reclaimer, error) {
			f.gc.got = o
			return f.gc, nil
		},
		// No test reaches a real tracker: with no pack it would be GitHub's.
		Tracker: func() (ticketGetter, error) { return nil, errNoTestTracker },
		Queue:   func() (ticketQueue, error) { return nil, errNoTestTracker },
		Ready:   func(pack.Pack) (readyLister, error) { return nil, errNoTestTracker },
		Editor:  func() (ticketEditor, error) { return nil, errNoTestTracker },
		Answers: func() (tracker.CommentLister, error) { return nil, errNoTestTracker },
		Bounces: func() (bounceTracker, error) { return nil, errNoTestTracker },
	})
	// GitHub's fake answers at once: a loaded machine must not decide
	// whether a page sees what it read.
	f.b.prReads.wait = waitLimit
	t.Cleanup(f.b.Close)
	return f
}

func TestBackendStatusShowsTheNamedRun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	st, err := f.b.RunStatus(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"AgenticForeman 0.1", "afm v0.1.0", "DEV-28", "review", "afm/dev-28", "#8"} {
		if !strings.Contains(st.Text, want) {
			t.Errorf("status lacks %q:\n%s", want, st.Text)
		}
	}
	if st.Run.ID != f.run.ID || len(st.Tickets) != 4 {
		t.Errorf("status = %+v", st)
	}
	old, err := f.b.RunStatus(ctx, api.RunRef(f.run.ID-1))
	if err != nil || old.Run.Epic != "Old" {
		t.Fatalf("status of run 1 = %+v, %v", old, err)
	}
	if _, err := f.b.RunStatus(ctx, 99); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("unknown run: %v, want ErrNotFound", err)
	}
}

func TestBackendStatusWithNoRuns(t *testing.T) {
	t.Parallel()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	b := newBackend(st, backendConfig{})
	if _, err := b.RunStatus(context.Background(), api.Latest); !errors.Is(err, api.ErrNotFound) || !strings.Contains(err.Error(), "no runs yet") {
		t.Fatalf("err = %v, want not found saying no runs yet", err)
	}
}

func TestBackendTickets(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	ts, err := f.b.Tickets(ctx, api.Latest)
	if err != nil || len(ts) != 4 || ts[0].Key != "DEV-28" || ts[0].PR != 8 {
		t.Fatalf("Tickets = %+v, %v", ts, err)
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-29")
	if err != nil || tk.State != "building" {
		t.Fatalf("Ticket = %+v, %v", tk, err)
	}
	if _, err := f.b.Ticket(ctx, api.Latest, "DEV-1"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("unknown ticket: %v", err)
	}
}

// A queued ticket not yet started is listed with why it waits, in the
// tickets, the report's lines and afm status.
func TestBackendListsQueuedTicketsWithWhyTheyWait(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	why := "waits for DEV-29: they share the surface api (a conflict set)"
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-35", State: scheduler.StateQueued, Waits: why}); err != nil {
		t.Fatal(err)
	}
	ts, err := f.b.Tickets(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(ts, func(tk api.Ticket) bool { return tk.Key == "DEV-35" })
	if i < 0 || ts[i].State != "queued" || ts[i].WaitReason != why {
		t.Fatalf("Tickets = %+v; want DEV-35 queued saying why it waits", ts)
	}
	rep, err := f.b.Report(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	j := slices.IndexFunc(rep.Lines, func(l api.TicketLine) bool { return l.Ticket == "DEV-35" })
	if j < 0 || rep.Lines[j].WaitReason != why {
		t.Errorf("report lines = %+v; want DEV-35 saying why it waits", rep.Lines)
	}
	st, err := f.b.RunStatus(ctx, api.Latest)
	if err != nil || !strings.Contains(st.Text, "DEV-35  "+why) {
		t.Errorf("status = %q, %v; want DEV-35 and why it waits", st.Text, err)
	}
}

func TestBackendTicketShowsWhereCIStands(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28"); err != nil || tk.CI != "" || tk.CIRounds != 0 {
		t.Fatalf("Ticket = %+v, %v; want no CI state before any CI event", tk, err)
	}
	for _, kind := range []string{scheduler.EventCIFailed, scheduler.EventCIFixRound, "pr_approved"} {
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: kind, Subject: "DEV-28", Body: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	if err != nil || tk.CI != scheduler.CIFixing || tk.CIRounds != 1 || tk.CIReason != "" {
		t.Errorf("Ticket = %+v, %v; want CI fixing in round 1", tk, err)
	}
}

func TestBackendTicketShowsEachRerunAndFixRoundWithWhy(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	evs := []store.Event{
		{Kind: scheduler.EventCIRerun, Body: `{"pr":5,"head":"h1","checks":["test"],"why":{"test":"flaky"},` +
			`"rule":"failing_tests_outside_change","attempt":2,"tests":{"test":["example.com/p.TestA"]}}`},
		{Kind: scheduler.EventCIFixRound, Body: `{"pr":5,"head":"h1","checks":["Claude review"],"round":1,"why":{"Claude review":"a review check"}}`},
	}
	for _, e := range evs {
		e.RunID, e.Subject = f.run.ID, "DEV-28"
		if _, err := f.st.AppendEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	if err != nil || len(tk.CIActions) != 2 {
		t.Fatalf("Ticket = %+v, %v; want a rerun and a fix round", tk, err)
	}
	rerun, fix := tk.CIActions[0], tk.CIActions[1]
	if rerun.Action != "rerun" || rerun.Head != "h1" || !reflect.DeepEqual(rerun.Checks[0], api.CICheck{Name: "test", Why: "flaky",
		Tests: []string{"example.com/p.TestA"}}) || rerun.Rule != scheduler.RuleOutsideChange || rerun.Attempt != 2 || rerun.At.IsZero() {
		t.Errorf("rerun = %+v, want test rerun on h1 as flaky, its rule, attempt 2 and failing test", rerun)
	}
	if fix.Action != "fix_round" || fix.Round != 1 || !reflect.DeepEqual(fix.Checks[0], api.CICheck{Name: "Claude review", Why: "a review check"}) {
		t.Errorf("fix round = %+v, want round 1 for the review check", fix)
	}
}

func TestBackendTicketListsTheChecksItsCIVerdictCounted(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	body := `{"pr":5,"head":"h1","checks":["Swagger"],"results":[{"name":"test","result":"passed"},` +
		`{"name":"Swagger","result":"failed"},{"name":"Vercel","result":"failed","ignored":true}]}`
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventCIFailed, Subject: "DEV-28", Body: body}); err != nil {
		t.Fatal(err)
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	want := []api.CIResult{{Name: "test", Result: "passed"}, {Name: "Swagger", Result: "failed"}, {Name: "Vercel", Result: "failed", Ignored: true}}
	if err != nil || !slices.Equal(tk.CIChecks, want) {
		t.Errorf("Ticket CIChecks = %+v, %v; want %+v", tk.CIChecks, err, want)
	}
}

func TestBackendTicketSaysWhenBranchRulesCannotBeRead(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	body := `{"pr":5,"head":"h1","checks":["test"],"rules":"HTTP 403: Upgrade to GitHub Pro"}`
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventCIFailed, Subject: "DEV-28", Body: body}); err != nil {
		t.Fatal(err)
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	if err != nil || tk.CI != scheduler.CIFailed || !strings.Contains(tk.CIReason, "Upgrade to GitHub Pro") {
		t.Errorf("Ticket = %+v, %v; want CI failed with the reason the rules could not be read", tk, err)
	}
}

func TestBackendTicketSaysCIHasReportedNoChecksYet(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	e := store.Event{RunID: f.run.ID, Kind: scheduler.EventCIPending, Subject: "DEV-28", Body: `{"pr":5,"head":"h1","no_checks":true}`}
	if _, err := f.st.AppendEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	if err != nil || tk.CI != scheduler.CIPending || tk.CIWaiting != "waiting for CI: no checks reported yet (0 min)" {
		t.Errorf("Ticket = %+v, %v; want CI pending, waiting with no checks reported yet", tk, err)
	}
}

func TestBackendTicketShowsAPackShapedBranch(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	const branch = "fix/XY-3931-unlock-keeps-badge"
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "XY-3931", State: "building", Branch: branch}); err != nil {
		t.Fatal(err)
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "XY-3931")
	if err != nil || tk.Branch != branch {
		t.Errorf("Ticket = %+v, %v; want branch %s", tk, err, branch)
	}
}

func TestBackendTicketShowsWhereAStallStands(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28"); err != nil || tk.Stall != "" || tk.StallReason != "" {
		t.Fatalf("Ticket = %+v, %v; want no stall state before any stall event", tk, err)
	}
	for _, e := range []store.Event{
		{Kind: scheduler.EventStalled, Body: `{"reason":"builder reported blocked: stuck"}`},
		{Kind: scheduler.EventCIFailed, Body: `{}`},
		{Kind: scheduler.EventStallAsked, Body: `{}`},
		{Kind: scheduler.EventStallRetry, Body: `{"decision":"a fresh builder can do it"}`},
	} {
		e.RunID, e.Subject = f.run.ID, "DEV-28"
		if _, err := f.st.AppendEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	if err != nil || tk.Stall != scheduler.StallRetried || tk.StallReason != "a fresh builder can do it" || tk.CI != scheduler.CIFailed {
		t.Errorf("Ticket = %+v, %v; want the stall retried with the architect's reason and CI still read", tk, err)
	}
}

func TestBackendTicketShowsTheBaseMerges(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	for _, body := range []string{
		`{"merge":1,"base":"b1","conflicts":["a.go"],"reviewed":true}`,
		`{"merge":2,"base":"b2","files":["docs/a.md"],"reviewed":true}`,
	} {
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventBaseMerged, Subject: "DEV-28", Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	if err != nil || len(tk.BaseMerges) != 2 {
		t.Fatalf("Ticket = %+v, %v; want both base merges", tk, err)
	}
	got := tk.BaseMerges[1]
	if got.Merge != 2 || got.Base != "b2" || !slices.Equal(got.Files, []string{"docs/a.md"}) || !got.Reviewed || got.At.IsZero() {
		t.Errorf("second merge = %+v, want merge 2 of b2, reviewed, changing docs/a.md, with its time", got)
	}
	if !slices.Equal(tk.BaseMerges[0].Conflicts, []string{"a.go"}) {
		t.Errorf("first merge = %+v, want its conflicts", tk.BaseMerges[0])
	}
}

func TestBackendTicketShowsTheLogsEachCIFixRoundSent(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	body := `{"pr":5,"head":"h1","checks":["Integration Tests"],"round":1,` +
		`"logs":[{"check":"Integration Tests","job":20},{"check":"Integration Shard 3","job":23,"for":"Integration Tests"}]}`
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventCIFixRound, Subject: "DEV-28", Body: body}); err != nil {
		t.Fatal(err)
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	if err != nil || len(tk.CIActions) != 1 {
		t.Fatalf("Ticket = %+v, %v; want one fix round", tk, err)
	}
	got := tk.CIActions[0]
	want := []api.CILog{{Check: "Integration Tests", Job: 20}, {Check: "Integration Shard 3", Job: 23, For: "Integration Tests"}}
	if got.Action != "fix_round" || got.Round != 1 || got.Head != "h1" || len(got.Checks) != 1 || got.Checks[0].Name != "Integration Tests" ||
		!slices.Equal(got.Logs, want) || got.At.IsZero() {
		t.Errorf("fix round = %+v, want round 1 on h1 with the summary's and the shard's logs", got)
	}
}

func TestBackendTicketShowsWhatAgentItWaitsFor(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28"); err != nil || tk.Waits != "" {
		t.Fatalf("Ticket = %+v, %v; want it waiting for nothing before any event", tk, err)
	}
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventSlotWaiting, Subject: "DEV-28",
		Body: `{"role":"qa"}`}); err != nil {
		t.Fatal(err)
	}
	if tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28"); err != nil || tk.Waits != scheduler.RoleQA {
		t.Errorf("Ticket = %+v, %v; want it waiting for QA", tk, err)
	}
}

func TestBackendTicketShowsWhyItWaitsForCapacity(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28"); err != nil || tk.Capacity != "" || tk.CapacityReason != "" {
		t.Fatalf("Ticket = %+v, %v; want no capacity state before any capacity event", tk, err)
	}
	const why = "load average 9.00 is at or over the cap of 8.00"
	e := store.Event{RunID: f.run.ID, Subject: "DEV-28", Kind: scheduler.EventCapacityWaiting, Body: `{"check":"load","reason":"` + why + `"}`}
	if _, err := f.st.AppendEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	if err != nil || tk.Capacity != scheduler.CapacityWaiting || tk.CapacityReason != why {
		t.Errorf("Ticket = %+v, %v; want it waiting for capacity with why", tk, err)
	}
}

func TestBackendTicketShowsTheMergeItWaitsFor(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28"); err != nil || tk.MergeWait != "" {
		t.Fatalf("Ticket = %+v, %v; want it waiting for no merge before any event", tk, err)
	}
	const why = "waiting for DEV-108 to merge"
	for _, c := range []struct{ kind, body, want string }{
		{scheduler.EventMergeWaiting, `{"wait":"` + why + `"}`, why},
		{scheduler.EventMergeCleared, `{}`, ""},
	} {
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Subject: "DEV-28", Kind: c.kind, Body: c.body}); err != nil {
			t.Fatal(err)
		}
		if tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28"); err != nil || tk.MergeWait != c.want {
			t.Errorf("after %s, Ticket = %+v, %v; want merge_wait %q", c.kind, tk, err, c.want)
		}
	}
}

// A ticket held in one run and started in the next shows the lease it got
// back, with the run and request it came from.
func TestBackendTicketShowsALeaseCarriedFromAnEarlierRun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	migrations := func(runID int64) {
		must(f.st.SaveSurface(ctx, store.Surface{RunID: runID, Name: "db.migrations", Paths: []string{"db/"}, Owner: "db"}))
	}
	migrations(f.run.ID)
	old, err := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "db.migrations", TicketKey: "DEV-28"})
	must(err)
	must(f.st.GrantMigration(ctx, f.run.ID, old.ID, "22", "free"))
	must(f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-28", State: "held"}))
	next, err := f.st.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "n", State: "running", Repo: "o/r"})
	must(err)
	migrations(next.ID)
	must(f.st.SaveTicket(ctx, store.Ticket{RunID: next.ID, Key: "DEV-28", State: "building"}))
	_, err = f.st.GrantProducedLeases(ctx, next.ID, "DEV-28")
	must(err)

	tk, err := f.b.Ticket(ctx, api.RunRef(next.ID), "DEV-28")
	must(err)
	if len(tk.Leases) != 1 {
		t.Fatalf("leases = %+v, want the carried one", tk.Leases)
	}
	l := tk.Leases[0]
	if l.Surface != "db.migrations" || l.State != store.LeaseGranted || l.Migration != "22" || l.CarriedRun != f.run.ID || l.CarriedRequest != old.ID {
		t.Errorf("lease = %+v, want db.migrations granted with 22, carried from run %d request %d", l, f.run.ID, old.ID)
	}
}

func TestBackendTicketShowsTheClaimItWaitsFor(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28"); err != nil || tk.ClaimWait != nil {
		t.Fatalf("Ticket = %+v, %v; want it waiting for no claim", tk, err)
	}
	if err := f.st.SaveSurface(ctx, store.Surface{RunID: f.run.ID, Name: "app.commands", Paths: []string{"internal/app/"}}); err != nil {
		t.Fatal(err)
	}
	held, _ := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "app.commands", TicketKey: "DEV-27"})
	if err := f.st.SetLeaseState(ctx, f.run.ID, held.ID, store.LeaseGranted, "free"); err != nil {
		t.Fatal(err)
	}
	claim, _ := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "app.commands", TicketKey: "DEV-28"})
	if err := f.st.WaitLease(ctx, f.run.ID, claim.ID, "DEV-27", "fine once DEV-27 is done"); err != nil {
		t.Fatal(err)
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	want := api.ClaimWait{Request: claim.ID, Surface: "app.commands", Holder: "DEV-27", Reason: "fine once DEV-27 is done"}
	if err != nil || tk.ClaimWait == nil || *tk.ClaimWait != want {
		t.Errorf("Ticket = %+v, %v; want claim_wait %+v", tk.ClaimWait, err, want)
	}
}

func TestBackendShowsEachDBAgentStep(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28"); err != nil || tk.DB != "" || tk.DBReason != "" || tk.Migration != "" {
		t.Fatalf("Ticket = %+v, %v; want no DB state before any DB event", tk, err)
	}
	for _, e := range []store.Event{
		{Kind: plan.EventDBClaimAsked, Body: `{"surface":"db.migrations","request":1}`},
		{Kind: plan.EventDBClaimGranted, Body: `{"surface":"db.migrations","request":1,"migration":"0042","reason":"free"}`},
		{Kind: plan.EventDBReviewAsked, Body: `{"files":["db/0042_drop_total.sql"]}`},
		{Kind: plan.EventDBReviewRefused, Body: `{"files":["db/0042_drop_total.sql"],"reason":"DEV-12 still reads total"}`},
	} {
		e.RunID, e.Subject = f.run.ID, "DEV-28"
		if _, err := f.st.AppendEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	if err != nil || tk.DB != plan.DBChangeRefused || tk.DBReason != "DEV-12 still reads total" || tk.Migration != "0042" {
		t.Errorf("Ticket = %+v, %v; want the change refused with why, and its migration id", tk, err)
	}
	evs, err := f.b.Events(ctx, api.Latest, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range evs {
		if strings.HasPrefix(e.Kind, "db_") {
			got = append(got, e.Kind)
		}
	}
	if len(got) != 4 {
		t.Errorf("DB events on the stream = %v, want all four steps", got)
	}
}

func TestBackendTicketShowsItsContractChange(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28"); err != nil || tk.ContractChange != "" {
		t.Fatalf("Ticket = %+v, %v; want no contract change before any event", tk, err)
	}
	for _, kind := range []string{hub.EventContractChangeRequested, scheduler.EventCIFailed, hub.EventContractChangeRefused} {
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: kind, Subject: "DEV-28", Body: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	if err != nil || tk.ContractChange != "refused" || tk.CI != scheduler.CIFailed {
		t.Errorf("Ticket = %+v, %v; want its change refused and CI still read", tk, err)
	}
}

func TestBackendQuestionsAndInbox(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	for _, m := range []store.Message{
		{RunID: f.run.ID, From: "builder-1", To: operator, Kind: store.KindQuestion, Body: "which db?"},
		{RunID: f.run.ID, From: "builder-2", To: "architect", Kind: store.KindQuestion, Body: "who owns auth?"},
		{RunID: f.run.ID, From: "builder-1", To: "builder-2", Kind: store.KindInfo, Body: "fyi"},
		{RunID: f.run.ID, From: "architect", To: operator, Kind: store.KindInfo, Body: "plan changed"},
	} {
		if _, err := f.st.SendMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	qs, err := f.b.Questions(ctx, api.Latest)
	if err != nil || len(qs) != 2 || qs[0].Body != "which db?" || qs[0].State != "open" {
		t.Fatalf("Questions = %+v, %v", qs, err)
	}
	if err := f.st.MarkRead(ctx, f.run.ID, qs[1].ID); err != nil {
		t.Fatal(err)
	}
	qs, _ = f.b.Questions(ctx, api.Latest)
	if qs[1].State != "read" {
		t.Fatalf("read question state = %q", qs[1].State)
	}
	// #8 is ready to merge; #10, still a draft, needs no one yet.
	f.prs.pulls[8] = github.Pull{Number: 8, State: github.Open, HeadSHA: "sha8", URL: "u8", MergeState: "clean"}
	f.prs.pulls[10] = github.Pull{Number: 10, State: github.Open, HeadSHA: "sha10", URL: "u10", MergeState: "draft"}
	items, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range items {
		got = append(got, it.Kind+" "+it.Subject)
	}
	want := []string{"merge DEV-28", "question builder-1", "message architect"}
	if !slices.Equal(got, want) {
		t.Fatalf("inbox = %q, want %q", got, want)
	}
	if !strings.Contains(items[0].Text, "afm merge DEV-28") {
		t.Fatalf("merge item says %q", items[2].Text)
	}
}

func TestBackendSayMessagesAnAgentAsTheOperator(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	m, err := f.b.Say(ctx, api.Latest, "builder-DEV-29", api.SayOptions{Body: "use sqlite"})
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := f.st.Inbox(ctx, f.run.ID, "builder-DEV-29")
	if err != nil || len(inbox) != 1 || inbox[0].From != operator || inbox[0].Body != "use sqlite" || inbox[0].ID != m.ID {
		t.Fatalf("agent's inbox = %+v, %v", inbox, err)
	}
}

// A message is stored only for an agent that has a turn running or still
// to come in the run, unless the caller asks to queue it anyway.
func TestBackendSayRefusesAnAgentThatIsNotRunning(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	for _, tk := range []store.Ticket{
		{RunID: f.run.ID, Key: "DEV-40", State: "held", Branch: "afm/dev-40"},
		{RunID: f.run.ID, Key: "DEV-41", State: "queued"},
	} {
		if err := f.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	old, err := f.st.CreateRun(ctx, store.Run{Epic: "Older", StartedBy: "n", State: "finished", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: old.ID, Key: "DEV-50", State: "building"}); err != nil {
		t.Fatal(err)
	}
	// The finished run is the newest, so the current one is named.
	cur := api.RunRef(f.run.ID)
	tests := []struct {
		run    api.RunRef
		agent  string
		refuse string // empty when the message is stored
	}{
		{cur, "builder-DEV-29", ""},
		{cur, "builder-DEV-41", ""}, // queued: the builder reads it when it starts
		{cur, "architect", ""},
		{cur, "builder-DEV-40", "the builder is not running; the ticket is held"},
		{cur, "builder-DEV-30", "the builder is not running; the ticket is done"},
		{cur, "builder-DEV-28", "the builder is not running; its pull request is open and waits for a person"},
		{cur, "qa-DEV-29", "QA has no inbox; message builder-DEV-29 instead"},
		{api.RunRef(old.ID), "builder-DEV-50", fmt.Sprintf("the builder is not running; run %d is finished", old.ID)},
		{api.RunRef(old.ID), "architect", fmt.Sprintf("architect is not running; run %d is finished", old.ID)},
	}
	for _, tt := range tests {
		t.Run(tt.agent, func(t *testing.T) { checkSay(ctx, t, f.b, tt.run, tt.agent, tt.refuse) })
	}
}

// checkSay sends agent a message, which is stored when refuse is empty and
// otherwise refused saying refuse, then stored once queued.
func checkSay(ctx context.Context, t *testing.T, b *backend, run api.RunRef, agent, refuse string) {
	t.Helper()
	_, err := b.Say(ctx, run, agent, api.SayOptions{Body: "hi"})
	if refuse == "" {
		if err != nil {
			t.Fatalf("Say = %v, want it stored", err)
		}
		return
	}
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), refuse) {
		t.Fatalf("Say = %v, want a conflict saying %q", err, refuse)
	}
	if _, err := b.Say(ctx, run, agent, api.SayOptions{Body: "hi", Queue: true}); err != nil {
		t.Fatalf("queued Say = %v, want it stored", err)
	}
}

// A ticket says who a message would reach and, when nobody would read it,
// why not.
func TestBackendTicketSaysWhoAMessageReaches(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-40", State: "held"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-41", State: "building"}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []store.Session{
		{ID: "b-41", RunID: f.run.ID, TicketKey: "DEV-41", Role: "builder"},
		{ID: "q-41", RunID: f.run.ID, TicketKey: "DEV-41", Role: "qa"},
	} {
		if err := f.st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		key  string
		want api.Reach
	}{
		{"DEV-29", api.Reach{To: "builder-DEV-29", Working: "builder"}},
		{"DEV-41", api.Reach{To: "builder-DEV-41", Working: "qa"}},
		{"DEV-40", api.Reach{To: "builder-DEV-40", Reason: "the builder is not running; the ticket is held"}},
		{"DEV-30", api.Reach{To: "builder-DEV-30", Reason: "the builder is not running; the ticket is done"}},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			got, err := f.b.Ticket(ctx, api.Latest, tt.key)
			if err != nil {
				t.Fatal(err)
			}
			if got.Message == nil || *got.Message != tt.want {
				t.Fatalf("message = %+v, want %+v", got.Message, tt.want)
			}
		})
	}
}

func TestBackendApprovalRequestAndMerge(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.b.RequestApproval(ctx, api.Latest, "DEV-28", "ann"); err != nil {
		t.Fatal(err)
	}
	if f.prs.repo != "o/r" || !slices.Equal(f.prs.reviews, []string{"#8 ann"}) {
		t.Fatalf("repo %q, reviews %q", f.prs.repo, f.prs.reviews)
	}
	res, err := f.b.Merge(ctx, api.Latest, "DEV-28", api.MergeOptions{Method: "squash", By: "naresh"})
	want := api.MergeResult{Ticket: "DEV-28", RunID: f.run.ID, PR: 8, Commit: "msha8", URL: "u8"}
	if err != nil || !reflect.DeepEqual(res, want) || !slices.Equal(f.prs.merges, []int{8}) {
		t.Fatalf("Merge = %+v, %v; merges %v; want %+v", res, err, f.prs.merges, want)
	}
	evs, err := f.st.ListEvents(ctx, f.run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range evs {
		kinds = append(kinds, e.Kind+" "+e.Subject)
	}
	// Every afm merge records its request, then its outcome.
	if !slices.Equal(kinds, []string{EventApprovalRequested + " DEV-28", EventOperatorMergeRequested + " DEV-28", EventOperatorMerged + " DEV-28"}) {
		t.Fatalf("events = %q", kinds)
	}
	// Who merged is the operator by name, and the tracker still reads the
	// merge commit from the same event.
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	if got := stepOf(steps, "merged").Actor; got != (api.Actor{Kind: api.ActorPerson, Name: "naresh"}) {
		t.Errorf("merged step actor = %+v, want naresh", got)
	}
	if got := mergedAs(evs); got != "msha8" {
		t.Errorf("merged as %q, want msha8", got)
	}
}

func TestBackendMergeGitHubRefusesIsAConflict(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.prs.mergeErr = fmt.Errorf("gh api repos/o/r/pulls/8/merge: HTTP 409: Head branch was modified: %w", github.ErrMergeRefused)
	_, err := f.b.Merge(context.Background(), api.Latest, "DEV-28", api.MergeOptions{Method: "squash"})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "Head branch was modified") {
		t.Fatalf("Merge = %v, want a conflict with GitHub's reason", err)
	}
}

// A gh merge call that times out on its own, well inside the merge's limit,
// leaves the merge unknown: it is recorded, telling the person what to do.
func TestBackendMergeWhoseGHCallTimesOutIsRecordedAsUnknown(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.prs.mergeErr = errors.New("gh api repos/o/r/pulls/8/merge: timed out after 1m0s: signal: killed")
	_, err := f.b.Merge(context.Background(), api.Latest, "DEV-28", api.MergeOptions{Method: "squash"})
	if !errors.Is(err, merge.ErrUnknown) || !strings.Contains(err.Error(), "check pull request #8") {
		t.Fatalf("Merge = %v, want an unknown merge telling the person to check the pull request", err)
	}
	evs, err := f.st.ListSubjectEvents(context.Background(), f.run.ID, "DEV-28", EventOperatorMergeUnknown)
	if err != nil || len(evs) != 1 || !strings.Contains(evs[0].Body, "check pull request #8") {
		t.Fatalf("unknown-merge events = %+v, %v; want one", evs, err)
	}
}

func TestBackendMergeGoesThroughTheMergeChecks(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	// DEV-31 consumes what DEV-28 produces, so it waits for DEV-28.
	if _, err := f.b.Merge(ctx, api.Latest, "DEV-31", api.MergeOptions{Method: "squash"}); !errors.Is(err, api.ErrConflict) ||
		!strings.Contains(err.Error(), "DEV-28 produces api") {
		t.Fatalf("consumer first: %v, want a conflict naming its producer", err)
	}
	f.prs.approval = github.Approval{}
	f.prs.setDecision(8, merge.ReviewRequired)
	if _, err := f.b.Merge(ctx, api.Latest, "DEV-28", api.MergeOptions{Method: "squash"}); !errors.Is(err, api.ErrConflict) ||
		!strings.Contains(err.Error(), "not approved") {
		t.Fatalf("unapproved: %v, want a conflict saying why", err)
	}
	if len(f.prs.merges) != 0 {
		t.Fatalf("merged %v after a refusal", f.prs.merges)
	}
}

// fakeStatuses is a tracker that knows only each ticket's status.
type fakeStatuses map[string]string

func (f fakeStatuses) Get(_ context.Context, key string) (tracker.Ticket, error) {
	s, ok := f[key]
	if !ok {
		return tracker.Ticket{}, fmt.Errorf("ticket %s: not found", key)
	}
	return tracker.Ticket{Key: key, Status: s}, nil
}

// producerOutsideRun replaces f's plan with one in which DEV-28 consumes
// what DEV-7, a ticket not in the run, produces.
func producerOutsideRun(t *testing.T, f *backendFixture) {
	t.Helper()
	body, err := json.Marshal(plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-7", Produces: []string{"db"}}, {Key: "DEV-28", Consumes: []string{"db"}},
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SavePlan(context.Background(), f.run.ID, string(body)); err != nil {
		t.Fatal(err)
	}
}

// A producer merged before this run is not among its tickets; the tracker
// says whether it is done. The tracker is opened only when it is needed.
func TestBackendMergeAsksTheTrackerAboutAProducerOutsideTheRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	squash := api.MergeOptions{Method: "squash"}
	for _, tt := range []struct {
		status string
		merged bool
	}{{"Done", true}, {"In Progress", false}} {
		t.Run(tt.status, func(t *testing.T) {
			f := newBackendFixture(t)
			producerOutsideRun(t, f)
			f.b.cfg.Tracker = func() (ticketGetter, error) { return fakeStatuses{"DEV-7": tt.status}, nil }
			_, err := f.b.Merge(ctx, api.Latest, "DEV-28", squash)
			if tt.merged && err != nil {
				t.Fatalf("Merge: %v; DEV-7 is done in the tracker", err)
			}
			if !tt.merged && (!errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "DEV-7 produces db")) {
				t.Fatalf("Merge = %v, want a conflict naming DEV-7", err)
			}
		})
	}

	f := newBackendFixture(t)
	f.b.cfg.Tracker = func() (ticketGetter, error) { return nil, errors.New("tracker opened") }
	if _, err := f.b.Merge(ctx, api.Latest, "DEV-28", squash); err != nil {
		t.Fatalf("Merge with every producer in the run: %v; the tracker is not needed", err)
	}
}

func TestTrackerDone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	opens := 0
	open := func() (ticketGetter, error) { opens++; return fakeStatuses{"DEV-7": "done", "DEV-8": "Todo"}, nil }
	done := trackerDone(open, "Done")
	for key, want := range map[string]bool{"DEV-7": true, "DEV-8": false} {
		if got, err := done(ctx, key); err != nil || got != want {
			t.Errorf("done(%s) = %v, %v; want %v", key, got, err, want)
		}
	}
	if _, err := done(ctx, "DEV-9"); err == nil || !strings.Contains(err.Error(), "DEV-9") {
		t.Errorf("unknown ticket: err = %v, want one naming it", err)
	}
	if opens != 1 {
		t.Errorf("tracker opened %d times, want once", opens)
	}
	failing := trackerDone(func() (ticketGetter, error) { return nil, ErrNoLinearKey }, "Done")
	if _, err := failing(ctx, "DEV-7"); !errors.Is(err, ErrNoLinearKey) {
		t.Errorf("tracker that cannot open: err = %v, want ErrNoLinearKey", err)
	}
}

// afm serve shutting down ends every call's context. A merge GitHub has
// been asked for still finishes, is read back and is recorded.
func TestBackendMergeInFlightAtShutdownIsRecorded(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.prs.onMerge = cancel
	res, err := f.b.Merge(ctx, api.Latest, "DEV-28", api.MergeOptions{Method: "squash"})
	if err != nil || res.Commit != "msha8" {
		t.Fatalf("Merge = %+v, %v; want the merge read back", res, err)
	}
	evs, err := f.st.ListSubjectEvents(context.Background(), f.run.ID, "DEV-28", EventOperatorMerged)
	if err != nil || len(evs) != 1 {
		t.Fatalf("merged events = %+v, %v; want the merge recorded", evs, err)
	}
}

func TestBackendMergeChoosesTheRun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	// A newer run of another repository has its own DEV-28 and pull request 8.
	other, err := f.st.CreateRun(ctx, store.Run{Epic: "Q", StartedBy: "n", State: "running", Repo: "o/other"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: other.ID, Key: "DEV-28", State: "review", PR: 8}); err != nil {
		t.Fatal(err)
	}
	savePlan(t, f.st, other)
	res, err := f.b.Merge(ctx, api.Latest, "DEV-28", api.MergeOptions{GitHubRepo: "o/r", Method: "squash"})
	if err != nil || res.RunID != f.run.ID || f.prs.repo != "o/r" {
		t.Fatalf("merge in o/r = %+v, %v (repo %q); want run %d", res, err, f.prs.repo, f.run.ID)
	}
	f.prs.pulls = map[int]github.Pull{} // the other repository's #8 is still open
	res, err = f.b.Merge(ctx, api.RunRef(other.ID), "DEV-28", api.MergeOptions{Method: "squash"})
	if err != nil || res.RunID != other.ID || f.prs.repo != "o/other" {
		t.Fatalf("merge in run %d = %+v, %v (repo %q)", other.ID, res, err, f.prs.repo)
	}
	if _, err := f.b.Merge(ctx, api.RunRef(other.ID), "DEV-28", api.MergeOptions{GitHubRepo: "o/r", Method: "squash"}); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("run of another repo: %v, want ErrInvalid", err)
	}
}

func TestBackendErrorStatuses(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	squash := api.MergeOptions{Method: "squash"}
	for _, tc := range []struct {
		name string
		err  func() error
		want error
	}{
		{"merge without a pull request", func() error { _, err := f.b.Merge(ctx, api.Latest, "DEV-29", squash); return err }, api.ErrNotFound},
		{"merge in a run without a pull request", func() error {
			_, err := f.b.Merge(ctx, api.RunRef(f.run.ID), "DEV-29", squash)
			return err
		}, api.ErrNotFound},
		{"approval without a pull request", func() error { return f.b.RequestApproval(ctx, api.Latest, "DEV-29", "ann") }, api.ErrNotFound},
		{"merge an unknown ticket", func() error { _, err := f.b.Merge(ctx, api.Latest, "DEV-1", squash); return err }, api.ErrNotFound},
		{"merge in an unknown run", func() error { _, err := f.b.Merge(ctx, 99, "DEV-28", squash); return err }, api.ErrNotFound},
		{"stop an unknown run", func() error { _, err := f.b.StopRun(ctx, 99); return err }, api.ErrNotFound},
		{"merge a pull request GitHub does not have", func() error {
			f.prs.pullErr = fmt.Errorf("pull request 8: %w", github.ErrNotFound)
			defer func() { f.prs.pullErr = nil }()
			_, err := f.b.Merge(ctx, api.Latest, "DEV-28", squash)
			return err
		}, api.ErrNotFound},
	} {
		if err := tc.err(); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	f.prs.pullErr = errors.New("gh: connection reset")
	_, err := f.b.Merge(ctx, api.Latest, "DEV-28", squash)
	if err == nil || errors.Is(err, api.ErrConflict) || errors.Is(err, api.ErrNotFound) {
		t.Errorf("GitHub failing: %v, want an internal failure", err)
	}
	if len(f.prs.merges) != 0 || len(f.prs.reviews) != 0 {
		t.Fatalf("GitHub was asked anyway: %v %v", f.prs.merges, f.prs.reviews)
	}
}

// GET /runs lists every run newest first, each with its ticket keys, how
// many tickets it has and how many merged, and its base once it has one.
func TestBackendRunsListsEveryRunNewestFirst(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SetRunBase(ctx, f.run.ID, "main"); err != nil {
		t.Fatal(err)
	}
	runs, err := f.b.Runs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("Runs = %+v, want 2", runs)
	}
	got, old := runs[0], runs[1]
	if got.Run.ID != f.run.ID || got.Run.Base != "main" || got.Tickets != 4 || got.Merged != 1 {
		t.Errorf("newest = %+v, want run %d on main with 4 tickets, 1 merged", got, f.run.ID)
	}
	if want := []string{"DEV-28", "DEV-29", "DEV-30", "DEV-31"}; !slices.Equal(got.Keys, want) {
		t.Errorf("newest keys = %v, want %v", got.Keys, want)
	}
	if old.Run.Epic != "Old" || old.Tickets != 0 || old.Merged != 0 || len(old.Keys) != 0 {
		t.Errorf("oldest = %+v", old)
	}
}

func TestBackendEventsAndReport(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	for _, k := range []string{"a", "b"} {
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: k, Subject: "DEV-28"}); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := f.b.Events(ctx, api.Latest, 0)
	if err != nil || len(evs) != 2 || evs[0].Kind != "a" || evs[0].RunID != f.run.ID {
		t.Fatalf("Events = %+v, %v", evs, err)
	}
	later, err := f.b.Events(ctx, api.Latest, evs[0].ID)
	if err != nil || len(later) != 1 || later[0].Kind != "b" {
		t.Fatalf("Events after %d = %+v, %v", evs[0].ID, later, err)
	}
	rep, err := f.b.Report(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if rep.States["review"] != 2 || rep.States["done"] != 1 || rep.Events != 2 {
		t.Fatalf("report = %+v", rep)
	}
	for _, want := range []string{"AgenticForeman 0.1", "4 tickets: 1 building, 1 done, 2 review", "2 events", "No agent usage recorded."} {
		if !strings.Contains(rep.Text, want) {
			t.Errorf("report lacks %q:\n%s", want, rep.Text)
		}
	}
}

// With no usage recorded, the report's lists are empty rather than null, so
// a client can iterate them without a nil check.
func TestBackendReportWithNoUsageHasEmptyLists(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	rep, err := f.b.Report(context.Background(), api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"usage":[]`, `"ticket_usage":[]`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("report JSON lacks %s:\n%s", want, body)
		}
	}
}

// The report shows what agents used, per ticket with each role's share,
// and for the whole run.
func TestBackendReportShowsUsage(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	for _, u := range []store.TurnUsage{
		{Role: "builder", Ticket: "DEV-28", Tokens: store.Tokens{Input: 10, CacheWrite: 2000, CacheRead: 30000, Output: 400, CostUSD: 1.5}},
		{Role: "builder", Ticket: "DEV-28", Tokens: store.Tokens{Input: 5, CacheWrite: 1000, CacheRead: 10000, Output: 100, CostUSD: 0.5}},
		{Role: "reviewer", Ticket: "DEV-28", Tokens: store.Tokens{Input: 1, Output: 50, CostUSD: 0.25}},
		{Role: "architect", Tokens: store.Tokens{Input: 3, Output: 20, CostUSD: 0.125}},
	} {
		u.RunID = f.run.ID
		if _, err := f.st.RecordTurnUsage(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := f.b.Report(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	wantRows := []api.Usage{
		{Role: "architect", Turns: 1, InputTokens: 3, OutputTokens: 20, CostUSD: 0.125},
		{Ticket: "DEV-28", Role: "builder", Turns: 2, InputTokens: 15, CacheWriteTokens: 3000, CacheReadTokens: 40000, OutputTokens: 500, CostUSD: 2},
		{Ticket: "DEV-28", Role: "reviewer", Turns: 1, InputTokens: 1, OutputTokens: 50, CostUSD: 0.25},
	}
	if !slices.Equal(rep.Usage, wantRows) {
		t.Errorf("Usage = %+v\nwant %+v", rep.Usage, wantRows)
	}
	wantTickets := []api.Usage{
		{Turns: 1, InputTokens: 3, OutputTokens: 20, CostUSD: 0.125},
		{Ticket: "DEV-28", Turns: 3, InputTokens: 16, CacheWriteTokens: 3000, CacheReadTokens: 40000, OutputTokens: 550, CostUSD: 2.25},
	}
	if !slices.Equal(rep.TicketUsage, wantTickets) {
		t.Errorf("TicketUsage = %+v\nwant %+v", rep.TicketUsage, wantTickets)
	}
	wantTotal := api.Usage{Turns: 4, InputTokens: 19, CacheWriteTokens: 3000, CacheReadTokens: 40000, OutputTokens: 570, CostUSD: 2.375}
	if rep.TotalUsage != wantTotal {
		t.Errorf("TotalUsage = %+v, want %+v", rep.TotalUsage, wantTotal)
	}
	for _, want := range []string{"Agent usage", "DEV-28", "  builder", "  reviewer", "(no ticket)", "  architect", "$2.25", "$2.38", "Total", "40000"} {
		if !strings.Contains(rep.Text, want) {
			t.Errorf("report lacks %q:\n%s", want, rep.Text)
		}
	}
}

func TestBackendGC(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	res, err := f.b.GC(ctx, api.GCOptions{Repo: "/r", Keep: time.Hour, DryRun: true})
	if err != nil || !res.DryRun || !slices.Equal(res.Removed, []string{"DEV-7"}) || f.gc.removed {
		t.Fatalf("dry run = %+v, %v (removed %v)", res, err, f.gc.removed)
	}
	if f.gc.got.Repo != "/r" || f.gc.got.Keep != time.Hour {
		t.Fatalf("gc options = %+v", f.gc.got)
	}
	res, err = f.b.GC(ctx, api.GCOptions{Repo: "/r", Keep: time.Hour})
	if err != nil || res.DryRun || !slices.Equal(res.Removed, []string{"DEV-7"}) || !f.gc.removed {
		t.Fatalf("gc = %+v, %v", res, err)
	}
	if _, err := f.b.GC(ctx, api.GCOptions{Repo: "/r", Keep: -time.Hour}); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("negative keep: %v", err)
	}
}

// A newer run starting must not leave an older run's building tickets open
// to gc; a finished run's building tickets are no one's.
func TestBackendGCKeepsWhatEveryRunningRunBuilds(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	newer, err := f.st.CreateRun(ctx, store.Run{Epic: "Q", StartedBy: "n", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	done, err := f.st.CreateRun(ctx, store.Run{Epic: "Z", StartedBy: "n", State: "finished", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range []store.Ticket{{RunID: newer.ID, Key: "DEV-40", State: "building"}, {RunID: done.ID, Key: "DEV-41", State: "building"}} {
		if err := f.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	f.gc.keys = []string{"DEV-29", "DEV-40", "DEV-41", "DEV-7"}
	res, err := f.b.GC(ctx, api.GCOptions{Repo: "/r", Keep: time.Hour, DryRun: true})
	if err != nil || !slices.Equal(res.Removed, []string{"DEV-41", "DEV-7"}) {
		t.Fatalf("gc = %+v, %v; want DEV-29 (older running run) and DEV-40 (newer) kept", res, err)
	}
}

func TestBackendStartsTheGitHubEventSourceForEachRun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	release := make(chan struct{})
	f.b.start = func(_ context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
		r, err := f.st.CreateRun(ctx, store.Run{Epic: o.Project, StartedBy: "n", State: "running", Repo: o.GitHubRepo})
		return r, func(context.Context) error { <-release; return nil }, err
	}
	a, err := f.b.StartRun(ctx, cli.RunOptions{Project: "A", GitHubRepo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.b.StartRun(ctx, cli.RunOptions{Project: "B", GitHubRepo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	// Each run starts its source in its own goroutine, so the test waits.
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	var started, stopped []int64
	eventually(func() bool {
		started, stopped = f.events.runs()
		return len(started) >= 2
	})
	slices.Sort(started)
	if !slices.Equal(started, []int64{a.ID, b.ID}) || len(stopped) != 0 {
		t.Fatalf("event sources started %v, stopped %v; want both runs started and none stopped", started, stopped)
	}
	close(release)
	released = true
	f.b.Close()
	_, stopped = f.events.runs()
	slices.Sort(stopped)
	if !slices.Equal(stopped, []int64{a.ID, b.ID}) {
		t.Fatalf("event sources stopped %v once the runs ended; want both", stopped)
	}
}

func TestBackendRunWithNoEventSourceDoesNotStart(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.start = func(context.Context, cli.RunOptions) (store.Run, buildFunc, error) {
		t.Error("prepared a run with no event source")
		return store.Run{}, nil, errors.New("unreachable")
	}
	f.b.cfg.Events = func(cli.RunOptions) (eventSource, error) {
		return nil, errors.New("github: repository \"x\" is not owner/name")
	}
	_, err := f.b.StartRun(context.Background(), cli.RunOptions{Project: "P", GitHubRepo: "x"})
	if err == nil || !strings.Contains(err.Error(), "owner/name") || errors.Is(err, api.ErrConflict) {
		t.Fatalf("err = %v, want the event source's error", err)
	}
}

// The real event source polls GitHub for the run's pull requests and stops
// before returning, so the store can close after it.
func TestRealEventSourceStops(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	// No gh here, so the source's polls fail without reaching GitHub.
	noGH := filepath.Join(t.TempDir(), "no-gh")
	pool := github.NewPool(github.Config{Bin: noGH})
	if _, err := realEvents(f.st, f.b.cfg.Log, pool)(cli.RunOptions{GitHubRepo: "not a repo"}); err == nil {
		t.Fatal("bad repository: want an error")
	}
	src, err := realEvents(f.st, f.b.cfg.Log, pool)(cli.RunOptions{GitHubRepo: "o/r", Poll: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	stop := src(context.Background(), f.run)
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(waitLimit):
		t.Fatal("stop did not return")
	}
}

func TestBackendStartsAndStopsARun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if _, err := f.b.StopRun(ctx, api.RunRef(f.run.ID)); !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "not started by this server") {
		t.Fatalf("stop a run started elsewhere: %v, want a conflict saying so", err)
	}
	var got cli.RunOptions
	built := make(chan struct{})
	f.b.start = func(_ context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
		got = o
		r, err := f.st.CreateRun(ctx, store.Run{Epic: o.Project, StartedBy: "n", State: "running", Repo: o.GitHubRepo})
		return r, func(ctx context.Context) error {
			close(built)
			<-ctx.Done()
			return errors.Join(ctx.Err(), f.st.SetRunState(context.WithoutCancel(ctx), r.ID, "stopped"))
		}, err
	}
	r, err := f.b.StartRun(ctx, cli.RunOptions{Project: "Next", GitHubRepo: "o/r", Version: "v0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	<-built
	if got.Store != f.path || got.Version != "v0.2.0" {
		t.Fatalf("run options = %+v; want the server's store and version", got)
	}
	if _, err := f.b.StartRun(ctx, cli.RunOptions{Project: "X", Store: "/elsewhere.db"}); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("other store: %v, want ErrInvalid", err)
	}
	stopped, err := f.b.StopRun(ctx, api.RunRef(r.ID))
	if err != nil || stopped.State != "stopping" {
		t.Fatalf("StopRun = %+v, %v", stopped, err)
	}
	f.b.Close()
	after, err := f.st.GetRun(ctx, r.ID)
	if err != nil || after.State != "stopped" {
		t.Fatalf("run after stop = %+v, %v", after, err)
	}
	if _, err := f.b.StopRun(ctx, api.RunRef(r.ID)); !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("stop again: %v, want a conflict saying it stopped", err)
	}
}

// A run left running by a server that crashed keeps its building tickets'
// leases forever, as building leases never expire. The next run this server
// starts interrupts those tickets and frees the leases; the runs it is
// building itself are left alone.
func TestBackendStartInterruptsRunsACrashedServerLeft(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SaveSurface(ctx, store.Surface{RunID: f.run.ID, Name: "api", Paths: []string{"api/"}}); err != nil {
		t.Fatal(err)
	}
	l, err := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "api", TicketKey: "DEV-29"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetLeaseState(ctx, f.run.ID, l.ID, store.LeaseGranted, "ok"); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	f.b.start = func(_ context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
		r, err := f.st.CreateRun(ctx, store.Run{Epic: o.Project, StartedBy: "n", State: store.RunRunning, Repo: o.GitHubRepo})
		return r, func(context.Context) error { <-release; return nil }, err
	}
	defer close(release)
	first, err := f.b.StartRun(ctx, cli.RunOptions{Project: "Next", GitHubRepo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-29"); tk.State != store.TicketInterrupted {
		t.Errorf("crashed run's building ticket = %s, want interrupted", tk.State)
	}
	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-28"); tk.State != "review" {
		t.Errorf("crashed run's ticket in review = %s, want review", tk.State)
	}
	leases, _ := f.st.ListLeases(ctx, f.run.ID)
	if len(leases) != 1 || leases[0].State != store.LeaseReleased {
		t.Errorf("crashed run's leases = %+v, want released", leases)
	}
	if r, _ := f.st.GetRun(ctx, f.run.ID); r.State != store.RunStopped {
		t.Errorf("crashed run = %s, want stopped", r.State)
	}
	evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, "run", api.EventRunEnded)
	if err != nil || len(evs) != 1 || !strings.Contains(evs[0].Body, "DEV-29") {
		t.Errorf("crashed run's end events = %+v, %v; want one naming DEV-29", evs, err)
	}

	// A second start leaves the run this server is building running.
	if _, err := f.b.StartRun(ctx, cli.RunOptions{Project: "Later", GitHubRepo: "o/r"}); err != nil {
		t.Fatal(err)
	}
	if r, _ := f.st.GetRun(ctx, first.ID); r.State != store.RunRunning {
		t.Errorf("this server's own run = %s, want running", r.State)
	}
}

// A run being started is recorded as running before it is registered as
// active, so a second start under way at the same time must not take it for
// a crashed run and interrupt it.
func TestBackendStartSkipsRecoveryWhileAnotherStartIsUnderWay(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	recorded := make(chan store.Run, 1)
	proceed := make(chan struct{})
	f.b.start = func(_ context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
		r, err := f.st.CreateRun(ctx, store.Run{Epic: o.Project, StartedBy: "n", State: store.RunRunning, Repo: o.GitHubRepo})
		if o.Project == "Slow" {
			recorded <- r
			<-proceed
		}
		return r, func(ctx context.Context) error { <-ctx.Done(); return nil }, err
	}
	defer f.b.Close()
	slow := make(chan error, 1)
	go func() {
		_, err := f.b.StartRun(ctx, cli.RunOptions{Project: "Slow", GitHubRepo: "o/r"})
		slow <- err
	}()
	first := <-recorded
	if _, err := f.b.StartRun(ctx, cli.RunOptions{Project: "Fast", GitHubRepo: "o/r"}); err != nil {
		t.Fatal(err)
	}
	if r, _ := f.st.GetRun(ctx, first.ID); r.State != store.RunRunning {
		t.Errorf("run still being started = %s, want running", r.State)
	}
	if evs, _ := f.st.ListSubjectEvents(ctx, first.ID, "run", api.EventRunEnded); len(evs) != 0 {
		t.Errorf("run still being started has end events %+v", evs)
	}
	close(proceed)
	if err := <-slow; err != nil {
		t.Fatal(err)
	}
}

func TestBackendRecordsHowARunItStartedEnded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		buildErr error
		want     string
	}{
		{"finished", nil, "finished"},
		{"stopped", errors.New("linear down"), "stopped: linear down"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBackendFixture(t)
			ctx := context.Background()
			f.b.start = func(_ context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
				r, err := f.st.CreateRun(ctx, store.Run{Epic: o.Project, StartedBy: "n", State: "running"})
				return r, func(context.Context) error { return tc.buildErr }, err
			}
			r, err := f.b.StartRun(ctx, cli.RunOptions{Project: "Next"})
			if err != nil {
				t.Fatal(err)
			}
			f.b.Close()
			evs, err := f.st.ListSubjectEvents(ctx, r.ID, "run", api.EventRunEnded)
			if err != nil || len(evs) != 1 || evs[0].Body != tc.want {
				t.Fatalf("end events = %+v, %v; want one saying %q", evs, err, tc.want)
			}
		})
	}
}

func TestBackendPlanUsesTheServersStoreAndVersion(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	var got cli.PlanOptions
	f.b.plan = func(_ context.Context, o cli.PlanOptions, w io.Writer) error {
		got = o
		if _, err := io.WriteString(w, "Plan for run 3\n"); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		return nil
	}
	res, err := f.b.Plan(context.Background(), cli.PlanOptions{Mode: cli.PlanShow, Project: "P", By: "ann", Version: "v0.0.1"})
	if err != nil || res.Text != "Plan for run 3\n" {
		t.Fatalf("Plan = %+v, %v", res, err)
	}
	if got.Store != f.path || got.Version != "v0.2.0" || got.By != "ann" {
		t.Fatalf("plan options = %+v; want the server's store and version, the caller's name", got)
	}
	if _, err := f.b.Plan(context.Background(), cli.PlanOptions{Store: "/elsewhere.db"}); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("other store: %v, want ErrInvalid", err)
	}
}

// Only a refusal because of afm's records is a conflict. A server with no
// Linear key, or one whose store fails, is not.
func TestBackendPlanAndStartErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		err      error
		conflict bool
	}{
		{"refused", fmt.Errorf("the plan for run 3 waits for approval: %w", ErrRefused), true},
		{"no linear key", ErrNoLinearKey, false},
		{"internal", errors.New("database is locked"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBackendFixture(t)
			f.b.plan = func(context.Context, cli.PlanOptions, io.Writer) error { return tc.err }
			f.b.start = func(context.Context, cli.RunOptions) (store.Run, buildFunc, error) { return store.Run{}, nil, tc.err }
			_, planErr := f.b.Plan(context.Background(), cli.PlanOptions{Mode: cli.PlanApprove, Project: "P"})
			_, startErr := f.b.StartRun(context.Background(), cli.RunOptions{Project: "P"})
			for what, err := range map[string]error{"plan": planErr, "start": startErr} {
				if !errors.Is(err, tc.err) || errors.Is(err, api.ErrConflict) != tc.conflict {
					t.Errorf("%s: %v; want %v, conflict %v", what, err, tc.err, tc.conflict)
				}
			}
		})
	}
}

// The real refusals are ErrRefused, so the API answers them with 409.
func TestPlanRefusalsAreRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	o := cli.RunOptions{Project: "P", Team: "T", GitHubRepo: "o/r"}
	if _, _, err := approvedRun(ctx, st, o, "n", nil); !errors.Is(err, ErrRefused) {
		t.Errorf("no plan: %v, want ErrRefused", err)
	}
	r, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "n", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	savePlan(t, st, r)
	if _, _, err := approvedRun(ctx, st, o, "n", nil); !errors.Is(err, ErrRefused) {
		t.Errorf("unapproved plan: %v, want ErrRefused", err)
	}
	_, _, err = prepare(ctx, cli.RunOptions{Version: "devel"}, pack.Default(), func(string) string { return "" }, t.TempDir())
	if !errors.Is(err, ErrRefused) {
		t.Errorf("dev build: %v, want ErrRefused", err)
	}
	_, _, err = prepare(ctx, cli.RunOptions{Version: "devel", AllowDevBuild: true}, pack.Default(), func(string) string { return "" }, t.TempDir())
	if !errors.Is(err, ErrNoGitHubRepo) {
		t.Errorf("no repository: %v, want ErrNoGitHubRepo", err)
	}
	_, _, err = prepare(ctx, cli.RunOptions{Version: "devel", AllowDevBuild: true}, linearPack(), func(string) string { return "" }, t.TempDir())
	if !errors.Is(err, ErrNoLinearKey) {
		t.Errorf("no key: %v, want ErrNoLinearKey", err)
	}
}

func TestServeRefusesAnAddressOtherMachinesCanReach(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Cancelled up front: were an address let through, Serve would return
	// at once instead of serving until the test timed out.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, addr := range []string{"0.0.0.0:0", ":0", "192.168.1.5:0", "example.com:0", "nonsense"} {
		err := Serve(ctx, cli.ServeOptions{Addr: addr, Store: filepath.Join(dir, "afm.db"), TokenFile: filepath.Join(dir, "tok")})
		if err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Errorf("Serve on %s: %v, want a loopback refusal", addr, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "tok")); err == nil {
		t.Error("a refused Serve still wrote a token")
	}
}

// listen opens a listener on a free loopback port.
func listen(t *testing.T) net.Listener {
	t.Helper()
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestServeAnswersOnlyWithTheToken(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l := listen(t)
	addr := l.Addr().String()
	_ = l.Close()
	o := cli.ServeOptions{Addr: addr, Store: filepath.Join(dir, "afm.db"), TokenFile: filepath.Join(dir, "api.token"), Version: "v0.2.0"}
	seedStore(t, o.Store)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, o) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	}()
	env := map[string]string{"AFM_API_ADDR": addr, "AFM_API_TOKEN_FILE": o.TokenFile}
	waitUntil(t, "the server to answer", func() bool {
		c, err := connect(func(k string) string { return env[k] }, dir, "")
		if err != nil {
			return false
		}
		_, err = c.Tickets(ctx, api.Latest)
		return err == nil || strings.Contains(err.Error(), "no runs yet")
	})
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+addr+"/tickets", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("call without the token: %d, want 401", resp.StatusCode)
	}
}

// Recovery takes every run recorded as running that this server is not
// building for a crashed one, so a second server on the same store would
// interrupt the first's live runs. It must refuse to start, naming the first.
func TestServeRefusesAStoreAnotherServerUses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "afm.db")
	l := listen(t)
	addr := l.Addr().String()
	_ = l.Close()
	o := cli.ServeOptions{Addr: addr, Store: dbPath, TokenFile: filepath.Join(dir, "api.token")}
	seedStore(t, dbPath)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func(o cli.ServeOptions) { done <- Serve(ctx, o) }(o)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("first Serve: %v", err)
		}
	}()
	// Asked with its own token, so the answer is this server's and not
	// another test's that took the port.
	env := map[string]string{"AFM_API_ADDR": addr, "AFM_API_TOKEN_FILE": o.TokenFile}
	waitUntil(t, "the first server to take the store", func() bool {
		c, err := connect(func(k string) string { return env[k] }, dir, "")
		if err != nil {
			return false
		}
		_, err = c.Server(ctx)
		return err == nil
	})
	other := listen(t)
	o.Addr = other.Addr().String()
	_ = other.Close()
	// Bounded, so a second server let through fails the test instead of
	// serving until it times out.
	second, stop := context.WithTimeout(ctx, waitLimit)
	defer stop()
	err := Serve(second, o)
	if err == nil || !strings.Contains(err.Error(), "another afm serve") || !strings.Contains(err.Error(), addr) ||
		!strings.Contains(err.Error(), fmt.Sprintf("pid %d", os.Getpid())) {
		t.Fatalf("second Serve: %v, want a refusal naming the first server", err)
	}
}

// TestWatchStreamsEventsAppendedByAnotherStoreConnection is the event stream
// end to end: a run in another process appends to the store, and a client
// following GET /events sees it.
func TestWatchStreamsEventsAppendedByAnotherStoreConnection(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	s, err := api.NewServer(f.b, api.ServerConfig{Token: "tok", Poll: 5 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	l := listen(t)
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()

	other, err := store.Open(context.Background(), f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+l.Addr().String()+"/events", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := other.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: "ticket_state", Subject: "DEV-29", Body: "review"}); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "data: ") && strings.Contains(sc.Text(), `"subject":"DEV-29"`) {
			return
		}
	}
	t.Fatalf("event never arrived: %v", sc.Err())
}

func TestConnectReadsTheAddressAndToken(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if _, err := connect(func(string) string { return "" }, home, ""); err == nil || !strings.Contains(err.Error(), "afm serve") {
		t.Fatalf("no token file: %v", err)
	}
	if _, err := api.EnsureToken(filepath.Join(home, ".afm", "api.token")); err != nil {
		t.Fatal(err)
	}
	if _, err := connect(func(string) string { return "" }, home, ""); err != nil {
		t.Fatalf("default token file: %v", err)
	}
	bad := map[string]string{"AFM_API_ADDR": "10.0.0.1:7765"}
	if _, err := connect(func(k string) string { return bad[k] }, home, ""); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("remote address: %v, want a loopback refusal", err)
	}
}
