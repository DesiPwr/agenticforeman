package ship

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

type fakeTracker struct {
	moves    []string // "KEY>State"
	comments []string // "KEY: body"
	moveErr  map[string]error
	// status is each ticket's status as Get reads it; tries counts every
	// MoveTo, failed ones too.
	status map[string]string
	tries  int
}

func (f *fakeTracker) MoveTo(_ context.Context, key, state string) error {
	f.tries++
	if err := f.moveErr[key]; err != nil {
		return err
	}
	f.moves = append(f.moves, key+">"+state)
	if f.status != nil {
		f.status[key] = state
	}
	return nil
}

func (f *fakeTracker) Get(_ context.Context, key string) (tracker.Ticket, error) {
	st, ok := f.status[key]
	if !ok {
		return tracker.Ticket{}, fmt.Errorf("fake tracker: %s: %w", key, tracker.ErrNotFound)
	}
	return tracker.Ticket{Key: key, Status: st}, nil
}

func (f *fakeTracker) Comment(_ context.Context, key, body string) error {
	f.comments = append(f.comments, key+": "+body)
	return nil
}

type fakeHost struct {
	open    map[string]github.PR // by head branch
	states  map[int]github.Status
	created []github.NewPR
	err     map[int]error
	// noDrafts makes the repo one without drafts; drafted are the pull
	// requests converted to drafts.
	noDrafts bool
	drafted  []int
	// bodies are open pull requests' descriptions by number, and edits how
	// often one was replaced.
	bodies map[int]string
	edits  int
}

func (f *fakeHost) FindOpen(_ context.Context, head string) (github.PR, bool, error) {
	pr, ok := f.open[head]
	return pr, ok, nil
}

func (f *fakeHost) Create(_ context.Context, p github.NewPR) (github.PR, error) {
	f.created = append(f.created, p)
	if p.Draft && f.noDrafts {
		return github.PR{}, fmt.Errorf("open pull request for %s: %w", p.Head, github.ErrNoDrafts)
	}
	pr := github.PR{Number: 10 + len(f.created), URL: "https://github.com/o/r/pull/11", Draft: p.Draft}
	f.open[p.Head] = pr
	return pr, nil
}

func (f *fakeHost) MarkDraft(_ context.Context, n int) error {
	if f.noDrafts {
		return fmt.Errorf("convert pull request %d to a draft: %w", n, github.ErrNoDrafts)
	}
	f.drafted = append(f.drafted, n)
	for head, pr := range f.open {
		if pr.Number == n {
			pr.Draft = true
			f.open[head] = pr
		}
	}
	return nil
}

func (f *fakeHost) Pull(_ context.Context, n int) (github.Pull, error) {
	return github.Pull{Number: n, Body: f.bodies[n]}, nil
}

func (f *fakeHost) EditBody(_ context.Context, n int, body string) error {
	f.bodies[n] = body
	f.edits++
	return nil
}

func (f *fakeHost) State(_ context.Context, n int) (github.Status, error) {
	if err := f.err[n]; err != nil {
		return github.Status{}, err
	}
	return f.states[n], nil
}

type pushCall struct{ dir, remote, branch string }

func setup(t *testing.T) (*Publisher, *fakeTracker, *fakeHost, *[]pushCall) {
	t.Helper()
	tr := &fakeTracker{moveErr: map[string]error{}}
	host := &fakeHost{open: map[string]github.PR{}, states: map[int]github.Status{}, err: map[int]error{}, bodies: map[int]string{}}
	var pushes []pushCall
	push := func(_ context.Context, dir, remote, branch string) error {
		pushes = append(pushes, pushCall{dir, remote, branch})
		return nil
	}
	p, err := New(tr, host, push, Config{Base: "main", Remote: "origin", ReviewState: "In Review", DoneState: "Done"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return p, tr, host, &pushes
}

var ticket = Ticket{
	Key:         "DEV-27",
	Title:       "Kernel: GitHub pull requests",
	URL:         "https://linear.app/x/issue/DEV-27",
	Description: "Push and open a PR.\n\n## Acceptance criteria\n\n* A PR is opened\n* Merging moves the ticket to Done\n\n## Notes\nnot criteria",
}

var work = Work{Dir: "/wt/dev-27", Branch: "afm/dev-27-kernel-github-pull-requests", Summary: "Built the GitHub adapter."}

func TestPublish(t *testing.T) {
	p, tr, host, pushes := setup(t)

	pr, err := p.Publish(context.Background(), ticket, work)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if want := []pushCall{{"/wt/dev-27", "origin", work.Branch}}; !slices.Equal(*pushes, want) {
		t.Errorf("pushes = %+v, want %+v", *pushes, want)
	}
	if len(host.created) != 1 {
		t.Fatalf("created %d PRs, want 1", len(host.created))
	}
	got := host.created[0]
	if got.Base != "main" || got.Head != work.Branch || got.Title != "Kernel: GitHub pull requests (DEV-27)" {
		t.Errorf("PR = %+v", got)
	}
	for _, want := range []string{"DEV-27", ticket.URL, "Built the GitHub adapter.", "## Acceptance criteria", "* A PR is opened", "* Merging moves the ticket to Done"} {
		if !strings.Contains(got.Body, want) {
			t.Errorf("PR body lacks %q:\n%s", want, got.Body)
		}
	}
	if strings.Contains(got.Body, "not criteria") {
		t.Errorf("PR body includes the section after the criteria:\n%s", got.Body)
	}
	if want := []string{"DEV-27>In Review"}; !slices.Equal(tr.moves, want) {
		t.Errorf("moves = %v, want %v", tr.moves, want)
	}
	if len(tr.comments) != 1 || !strings.Contains(tr.comments[0], pr.URL) {
		t.Errorf("comments = %v, want one naming %s", tr.comments, pr.URL)
	}
}

// A ticket whose own pull request merged while a round ran on it gets no
// push and no other pull request; one whose pull request was closed
// unmerged, or that has none, opens one as before.
func TestPublishOpensNoOtherPullRequestOnceTheTicketsMerged(t *testing.T) {
	tests := []struct {
		name     string
		state    github.State
		readErr  error
		wantErr  string // empty for none
		wantOpen bool
	}{
		{name: "merged", state: github.Merged, wantErr: ErrMerged.Error()},
		{name: "closed unmerged", state: github.Closed, wantOpen: true},
		{name: "unreadable", readErr: errors.New("502"), wantErr: "502"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _, host, pushes := setup(t)
			host.states[7] = github.Status{State: tt.state, URL: "https://github.com/o/r/pull/7"}
			host.err[7] = tt.readErr
			w := work
			w.PR = 7
			_, err := p.Publish(context.Background(), ticket, w)
			if got := errText(err); !strings.Contains(got, tt.wantErr) || (tt.wantErr == "") != (err == nil) {
				t.Fatalf("Publish = %v, want %q", err, tt.wantErr)
			}
			if opened := len(host.created) == 1 && len(*pushes) == 1; opened != tt.wantOpen {
				t.Errorf("created %d and pushed %d, want a new pull request: %v", len(host.created), len(*pushes), tt.wantOpen)
			}
		})
	}
}

// What Publish answers for a merged pull request is it and ErrMerged, with
// the tracker left alone: the run moves it to Done as for any merge.
func TestPublishAnswersTheMergedPullRequest(t *testing.T) {
	p, tr, host, _ := setup(t)
	host.states[7] = github.Status{State: github.Merged, URL: "https://github.com/o/r/pull/7"}
	w := work
	w.PR = 7
	pr, err := p.Publish(context.Background(), ticket, w)
	if !errors.Is(err, ErrMerged) || pr.Number != 7 || len(tr.moves) != 0 {
		t.Errorf("Publish = #%d, %v, moves %v; want #7, ErrMerged and no move", pr.Number, err, tr.moves)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// A new pull request opens as a draft, so GitHub asks no code owner to
// review it while its CI runs.
func TestPublishOpensADraft(t *testing.T) {
	p, _, host, _ := setup(t)
	pr, err := p.Publish(context.Background(), ticket, work)
	if err != nil {
		t.Fatal(err)
	}
	if len(host.created) != 1 || !host.created[0].Draft || !pr.Draft {
		t.Fatalf("created %+v, returned %+v; want one draft", host.created, pr)
	}
}

// A push to a pull request ready for review (a CI fix, a base update, a
// rework) makes it a draft first, so no one is asked to review the push
// before its CI is green again. One already a draft is left as it is.
func TestPublishToAReadyPullRequestMakesItADraftBeforePushing(t *testing.T) {
	p, _, host, _ := setup(t)
	var order []string
	p.push = func(context.Context, string, string, string) error {
		order = append(order, "push", fmt.Sprintf("drafted %v", host.drafted))
		return nil
	}
	host.open[work.Branch] = github.PR{Number: 7, URL: "https://github.com/o/r/pull/7"}
	pr, err := p.Publish(context.Background(), ticket, work)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"push", "drafted [7]"}; !slices.Equal(order, want) {
		t.Fatalf("order = %v, want %v: drafted before the push", order, want)
	}
	if pr.Number != 7 || !pr.Draft || len(host.created) != 0 {
		t.Fatalf("pr = %+v, created %v; want #7 as a draft, none created", pr, host.created)
	}
	if _, err := p.Publish(context.Background(), ticket, work); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(host.drafted, []int{7}) {
		t.Fatalf("drafted %v, want #7 once: a draft is left as it is", host.drafted)
	}
}

// Where the repo has no drafts, afm opens the pull request ready for
// review as before, and says so once in the inbox; the build never fails.
func TestWithoutDraftsPublishOpensItReadyAndWarnsOnce(t *testing.T) {
	p, _, host, pushes := setup(t)
	host.noDrafts = true
	var warned []string
	p.cfg.Warn = func(_ context.Context, key, text string) { warned = append(warned, key+": "+text) }
	ctx := context.Background()
	pr, err := p.Publish(ctx, ticket, work)
	if err != nil {
		t.Fatalf("Publish without drafts = %v, want it opened ready", err)
	}
	if len(host.created) != 2 || !host.created[0].Draft || host.created[1].Draft || pr.Draft || pr.Number == 0 {
		t.Fatalf("created %+v, pr %+v; want a draft refused, then one opened ready", host.created, pr)
	}
	if _, err := p.Publish(ctx, ticket, work); err != nil {
		t.Fatalf("Publish again without drafts = %v", err)
	}
	if len(*pushes) != 2 {
		t.Fatalf("pushes = %v, want both", *pushes)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "DEV-27") || !strings.Contains(warned[0], "draft") {
		t.Fatalf("warned %v, want one warning about drafts", warned)
	}
}

func TestPublishLinksThePullRequestQASentBack(t *testing.T) {
	p, _, host, _ := setup(t)
	w := work
	w.Follows = 50
	if _, err := p.Publish(context.Background(), ticket, w); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if body := host.created[0].Body; !strings.Contains(body, "Follows #50") {
		t.Errorf("PR body lacks the link to #50:\n%s", body)
	}
	p, _, host, _ = setup(t)
	if _, err := p.Publish(context.Background(), ticket, work); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if body := host.created[0].Body; strings.Contains(body, "Follows") {
		t.Errorf("a first pull request names one it follows:\n%s", body)
	}
}

func TestPublishTitlesThePRInThePacksShape(t *testing.T) {
	tr := &fakeTracker{moveErr: map[string]error{}}
	host := &fakeHost{open: map[string]github.PR{}, states: map[int]github.Status{}, err: map[int]error{}}
	push := func(context.Context, string, string, string) error { return nil }
	shapes := naming.Shapes{Title: "{type}({scope}): {KEY} {summary}"}
	p, err := New(tr, host, push, Config{Base: "main", Remote: "origin", ReviewState: "In Review", DoneState: "Done", Title: shapes.PRTitleFor})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tk := ticket
	tk.Key, tk.Title = "XY-3931", "fix(unlock): Unlock keeps badge"
	if _, err := p.Publish(context.Background(), tk, Work{Dir: "/wt/xy-3931", Branch: "fix/XY-3931-unlock-keeps-badge"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if got, want := host.created[0].Title, "fix(unlock): XY-3931 Unlock keeps badge"; got != want {
		t.Errorf("PR title = %q, want %q", got, want)
	}
}

// a ticket changing only orbit/ and utils/ test files, its commits
// test(orbit) and test(utils), is titled test(orbit), never with no scope.
func TestPublishTitlesThePRFromTheBranchesChange(t *testing.T) {
	tr := &fakeTracker{moveErr: map[string]error{}}
	host := &fakeHost{open: map[string]github.PR{}, states: map[int]github.Status{}, err: map[int]error{}}
	push := func(context.Context, string, string, string) error { return nil }
	shapes := naming.Shapes{Title: "{type}({scope}): {KEY} {summary}"}
	var read string
	change := func(_ context.Context, dir string) (naming.Change, error) {
		read = dir
		return naming.Change{Commits: []string{"test(orbit): pin the clock", "test(utils): seed it"},
			Files: []string{"orbit/clock_test.go", "utils/rand_test.go"}}, nil
	}
	p, err := New(tr, host, push, Config{Base: "main", Remote: "origin", ReviewState: "In Review", DoneState: "Done",
		Title: shapes.PRTitleFor, Change: change})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tk := ticket
	tk.Key, tk.Title = "XY-4166", "Fix core-services main: flaky tests"
	if _, err := p.Publish(context.Background(), tk, Work{Dir: "/wt/xy-4166", Branch: "fix/XY-4166-x"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if got, want := host.created[0].Title, "test(orbit): XY-4166 Fix core-services main: flaky tests"; got != want || read != "/wt/xy-4166" {
		t.Errorf("PR title = %q read from %q, want %q from the worktree", got, read, want)
	}
}

func TestPublishOpensNoPRWithATitleOutOfShape(t *testing.T) {
	p, _, host, _ := setup(t)
	p.cfg.Title = func(string, string, naming.Change) (string, error) { return "feat(): ", errors.New("out of shape") }
	if _, err := p.Publish(context.Background(), ticket, work); err == nil || len(host.created) != 0 {
		t.Errorf("Publish = %v after %d creates, want an error and no pull request", err, len(host.created))
	}
}

func TestPublishOpensNoPRWhenTheChangeCannotBeRead(t *testing.T) {
	p, _, host, _ := setup(t)
	p.cfg.Change = func(context.Context, string) (naming.Change, error) { return naming.Change{}, errors.New("no git") }
	if _, err := p.Publish(context.Background(), ticket, work); err == nil || len(host.created) != 0 {
		t.Errorf("Publish = %v after %d creates, want an error and no pull request", err, len(host.created))
	}
}

// titleHost is a host that can retitle a pull request.
type titleHost struct {
	*fakeHost
	title   string
	commits []string
	edited  []string
}

func (h *titleHost) Pull(_ context.Context, n int) (github.Pull, error) {
	return github.Pull{Number: n, Title: h.title}, nil
}

func (h *titleHost) PullCommits(context.Context, int) ([]string, error) { return h.commits, nil }

func (h *titleHost) EditTitle(_ context.Context, _ int, title string) error {
	h.edited = append(h.edited, title)
	h.title = title
	return nil
}

func TestRetitleCorrectsTheTitleFromTheShapeAndCommits(t *testing.T) {
	host := &titleHost{fakeHost: &fakeHost{open: map[string]github.PR{}}, title: "feat: XY-4166 Fix core-services main",
		commits: []string{"test(orbit): pin the clock", "test(utils): seed it"}}
	shapes := naming.Shapes{Title: "{type}({scope}): {KEY} {summary}"}
	p, err := New(&fakeTracker{}, host, nil, Config{Base: "main", Remote: "origin", ReviewState: "R", DoneState: "D", Title: shapes.PRTitleFor})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got, err := p.PRTitle(ctx, 1797); err != nil || got != host.title {
		t.Fatalf("PRTitle = %q, %v", got, err)
	}
	got, err := p.Retitle(ctx, "XY-4166", "Fix core-services main", 1797, []string{"orbit/clock_test.go", "utils/rand_test.go"})
	want := "test(orbit): XY-4166 Fix core-services main"
	if err != nil || got != want || !slices.Equal(host.edited, []string{want}) {
		t.Errorf("Retitle = %q, %v; edited %q, want %q", got, err, host.edited, want)
	}
	// Already in shape: nothing to correct.
	if got, err := p.Retitle(ctx, "XY-4166", "Fix core-services main", 1797, []string{"orbit/clock_test.go"}); err != nil || got != "" || len(host.edited) != 1 {
		t.Errorf("second Retitle = %q, %v after %d edits, want no edit", got, err, len(host.edited))
	}
}

func TestRetitleNeedsAHostThatCanEditTitles(t *testing.T) {
	p, _, _, _ := setup(t)
	if _, err := p.Retitle(context.Background(), "DEV-27", "x", 1, nil); err == nil {
		t.Error("Retitle on a host that cannot edit titles: want an error")
	}
}

func TestPublishAgainReusesTheOpenPR(t *testing.T) {
	p, tr, host, _ := setup(t)
	ctx := context.Background()
	first, err := p.Publish(ctx, ticket, work)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	second, err := p.Publish(ctx, ticket, work)
	if err != nil {
		t.Fatalf("second Publish: %v", err)
	}
	if second != first || len(host.created) != 1 {
		t.Errorf("second Publish = %+v after %d creates, want the same PR and one create", second, len(host.created))
	}
	if len(tr.comments) != 1 {
		t.Errorf("comments = %v, want only the first", tr.comments)
	}
}

func TestPublishRefusesTicketsWithoutCriteria(t *testing.T) {
	p, _, host, pushes := setup(t)
	held := ticket
	held.Description = "No criteria."
	if _, err := p.Publish(context.Background(), held, work); err == nil {
		t.Fatal("Publish without criteria succeeded, want an error")
	}
	if len(*pushes) != 0 || len(host.created) != 0 {
		t.Errorf("pushed %d times and opened %d PRs for a held ticket", len(*pushes), len(host.created))
	}
}

func TestPublishStopsWhenThePushIsRejected(t *testing.T) {
	tr := &fakeTracker{}
	host := &fakeHost{open: map[string]github.PR{}}
	push := func(context.Context, string, string, string) error { return github.ErrRejected }
	p, err := New(tr, host, push, Config{Base: "main", Remote: "origin", ReviewState: "In Review", DoneState: "Done"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Publish(context.Background(), ticket, work); !errors.Is(err, github.ErrRejected) {
		t.Fatalf("err = %v, want ErrRejected", err)
	}
	if len(host.created) != 0 || len(tr.moves) != 0 {
		t.Errorf("opened %d PRs and made moves %v after a rejected push", len(host.created), tr.moves)
	}
}

func TestMergeMovesTicketToDoneWithinOnePoll(t *testing.T) {
	p, tr, host, _ := setup(t)
	ctx := context.Background()
	waiting := []Waiting{{Key: "DEV-27", PR: 11}}

	host.states[11] = github.Status{State: github.Open, URL: "https://github.com/o/r/pull/11"}
	res, err := p.Poll(ctx, waiting)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(res.Merged) != 0 || len(tr.moves) != 0 {
		t.Fatalf("an open PR moved the ticket: %+v, %v", res, tr.moves)
	}

	host.states[11] = github.Status{State: github.Merged, MergeCommit: "abc123", URL: "https://github.com/o/r/pull/11"}
	res, err = p.Poll(ctx, waiting)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if want := []Merged{{Key: "DEV-27", PR: 11, Commit: "abc123"}}; !slices.Equal(res.Merged, want) {
		t.Errorf("Merged = %+v, want %+v", res.Merged, want)
	}
	if want := []string{"DEV-27>Done"}; !slices.Equal(tr.moves, want) {
		t.Errorf("moves = %v, want %v", tr.moves, want)
	}
	if len(tr.comments) != 1 || !strings.HasSuffix(tr.comments[0], "Merged: https://github.com/o/r/pull/11") {
		t.Errorf("comments = %v, want one naming the pull request and no commit", tr.comments)
	}
}

func TestPollReportsClosedAndKeepsGoingPastErrors(t *testing.T) {
	p, tr, host, _ := setup(t)
	host.states[1] = github.Status{State: github.Closed}
	host.err[2] = errors.New("gh fell over")
	host.states[3] = github.Status{State: github.Merged, MergeCommit: "def"}
	tr.moveErr["DEV-4"] = errors.New("linear down")
	host.states[4] = github.Status{State: github.Merged, MergeCommit: "ghi"}

	res, err := p.Poll(context.Background(), []Waiting{{"DEV-1", 1}, {"DEV-2", 2}, {"DEV-3", 3}, {"DEV-4", 4}})
	if err == nil || !strings.Contains(err.Error(), "gh fell over") || strings.Contains(err.Error(), "linear down") {
		t.Errorf("err = %v, want GitHub's failure only: the failed move is in Unmoved", err)
	}
	if want := []Waiting{{"DEV-1", 1}}; !slices.Equal(res.Closed, want) {
		t.Errorf("Closed = %+v, want %+v", res.Closed, want)
	}
	// A merged pull request is merged whatever the tracker did:
	// DEV-4's failed move is reported apart, for the run to try again.
	if want := []Merged{{Key: "DEV-3", PR: 3, Commit: "def"}, {Key: "DEV-4", PR: 4, Commit: "ghi"}}; !slices.Equal(res.Merged, want) {
		t.Errorf("Merged = %+v, want %+v", res.Merged, want)
	}
	if len(res.Unmoved) != 1 || res.Unmoved[0].Key != "DEV-4" || !strings.Contains(fmt.Sprint(res.Unmoved[0].Err), "linear down") {
		t.Errorf("Unmoved = %+v, want DEV-4 with its move's error", res.Unmoved)
	}
	if slices.Contains(tr.moves, "DEV-1>Done") {
		t.Error("a closed, unmerged PR moved its ticket to Done")
	}
}

// a person merged with afm merge, and the tracker moved the ticket
// to Done on the merge, past the after-merge state Ready for QA. Every poll
// then tried to move it back to Ready for QA, failed on read-back, and never
// reported the merge. Now the merge is reported and nothing is written.
func TestPollWritesNothingForATicketTheTrackerHasPastTheMergeState(t *testing.T) {
	t.Parallel()
	tr := &fakeTracker{moveErr: map[string]error{}, status: map[string]string{"DEV-4": "Done"}}
	tr.moveErr["DEV-4"] = fmt.Errorf(`move DEV-4 to Ready for QA: reads back as "Done": %w`, tracker.ErrReadBack)
	host := &fakeHost{open: map[string]github.PR{}, states: map[int]github.Status{}, err: map[int]error{}}
	host.states[4] = github.Status{State: github.Merged, MergeCommit: "ghi", URL: "https://github.com/o/r/pull/4"}
	p, err := New(tr, host, github.Push, Config{Base: "main", Remote: "origin", ReviewState: "In Review", DoneState: "Ready for QA"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.Poll(context.Background(), []Waiting{{"DEV-4", 4}})
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if want := []Merged{{Key: "DEV-4", PR: 4, Commit: "ghi"}}; !slices.Equal(res.Merged, want) {
		t.Errorf("Merged = %+v, want %+v", res.Merged, want)
	}
	if len(res.Unmoved) != 0 {
		t.Errorf("Unmoved = %+v, want none: the tracker has it Done", res.Unmoved)
	}
	if tr.tries != 0 || len(tr.comments) != 0 {
		t.Errorf("made %d moves and comments %v, want no tracker write", tr.tries, tr.comments)
	}
}

// A move that fails on read-back because the tracker moved the ticket on
// past the merge state meanwhile is done, not a failure.
func TestPollTakesAReadBackPastTheMergeStateAsDone(t *testing.T) {
	t.Parallel()
	tr := &fakeTracker{moveErr: map[string]error{}, status: map[string]string{"DEV-4": "In Review"}}
	host := &fakeHost{open: map[string]github.PR{}, states: map[int]github.Status{}, err: map[int]error{}}
	host.states[4] = github.Status{State: github.Merged, MergeCommit: "ghi"}
	p, err := New(&raceTracker{fakeTracker: tr, to: "Done"}, host, github.Push, Config{Base: "main", Remote: "origin", ReviewState: "In Review", DoneState: "Ready for QA"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.Poll(context.Background(), []Waiting{{"DEV-4", 4}})
	if err != nil || len(res.Merged) != 1 || len(res.Unmoved) != 0 {
		t.Errorf("Poll = %+v, %v; want merged, nothing unmoved", res, err)
	}
}

// raceTracker is a tracker that moves the ticket to to itself as afm
// writes its move, so afm's move reads back as to.
type raceTracker struct {
	*fakeTracker
	to string
}

func (r *raceTracker) MoveTo(_ context.Context, key, state string) error {
	r.tries++
	r.status[key] = r.to
	return fmt.Errorf("move %s to %s: reads back as %q: %w", key, state, r.to, tracker.ErrReadBack)
}

// FinishMerge tries a failed after-merge move again: it moves and comments
// once the tracker takes it, and writes nothing once the tracker has the
// ticket past the merge state.
func TestFinishMergeMovesOrFindsItDone(t *testing.T) {
	t.Parallel()
	p, tr, _, _ := setup(t)
	tr.status = map[string]string{"DEV-4": "In Review", "DEV-5": "Done"}
	tr.moveErr["DEV-4"] = errors.New("linear down")
	u := Unmoved{Merged: Merged{Key: "DEV-4", PR: 4, Commit: "ghi"}, URL: "https://github.com/o/r/pull/4"}
	if err := p.FinishMerge(context.Background(), u); err == nil {
		t.Fatal("FinishMerge = nil while the tracker fails")
	}
	delete(tr.moveErr, "DEV-4")
	if err := p.FinishMerge(context.Background(), u); err != nil {
		t.Fatalf("FinishMerge: %v", err)
	}
	if !slices.Equal(tr.moves, []string{"DEV-4>Done"}) || len(tr.comments) != 1 || !strings.HasSuffix(tr.comments[0], "Merged: "+u.URL) {
		t.Errorf("moves %v, comments %v; want DEV-4 moved to Done with a comment naming its merge", tr.moves, tr.comments)
	}
	tries := tr.tries
	if err := p.FinishMerge(context.Background(), Unmoved{Merged: Merged{Key: "DEV-5", PR: 5}}); err != nil {
		t.Fatalf("FinishMerge of a Done ticket: %v", err)
	}
	if tr.tries != tries || len(tr.comments) != 1 {
		t.Errorf("wrote to a ticket the tracker has Done")
	}
}

// afm never moves a ticket out of a done state. Publishing for a
// ticket the tracker has done leaves it there.
func TestPublishLeavesATicketTheTrackerHasDone(t *testing.T) {
	t.Parallel()
	p, tr, _, _ := setup(t)
	tr.status = map[string]string{"DEV-27": "Done"}
	if _, err := p.Publish(context.Background(), ticket, work); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if tr.tries != 0 || tr.status["DEV-27"] != "Done" {
		t.Errorf("moves %v, status %s; want none, still Done", tr.moves, tr.status["DEV-27"])
	}
}

func TestNewValidates(t *testing.T) {
	ok := Config{Base: "main", Remote: "origin", ReviewState: "In Review", DoneState: "Done"}
	for name, mutate := range map[string]func(*Config){
		"no base":         func(c *Config) { c.Base = "" },
		"no remote":       func(c *Config) { c.Remote = "" },
		"no review state": func(c *Config) { c.ReviewState = "" },
		"no done state":   func(c *Config) { c.DoneState = "" },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := ok
			mutate(&cfg)
			if _, err := New(&fakeTracker{}, &fakeHost{}, github.Push, cfg); err == nil {
				t.Error("New succeeded, want an error")
			}
		})
	}
}

func TestPublishRunsThePushCheckFirst(t *testing.T) {
	p, tr, host, pushes := setup(t)
	var checked []string
	refused := errors.New("api/x.go is inside invoice-api")
	p.cfg.Check = func(_ context.Context, key, dir, branch string) error {
		checked = append(checked, key+" "+dir+" "+branch)
		return refused
	}
	_, err := p.Publish(context.Background(), ticket, Work{Dir: "/wt", Branch: "afm/dev-27"})
	if !errors.Is(err, refused) {
		t.Fatalf("Publish = %v, want the check's refusal", err)
	}
	if !slices.Equal(checked, []string{"DEV-27 /wt afm/dev-27"}) {
		t.Errorf("checked %v, want the ticket's worktree and branch", checked)
	}
	if len(*pushes) != 0 || len(host.created) != 0 || len(tr.moves) != 0 {
		t.Errorf("pushes %v, PRs %v, moves %v after a refused check, want none", *pushes, host.created, tr.moves)
	}

	p.cfg.Check = func(context.Context, string, string, string) error { return nil }
	if _, err := p.Publish(context.Background(), ticket, Work{Dir: "/wt", Branch: "afm/dev-27"}); err != nil {
		t.Fatalf("Publish after a passing check: %v", err)
	}
	if len(*pushes) != 1 {
		t.Errorf("pushes = %v, want one", *pushes)
	}
}

// A worktree whose origin is another repo is never pushed: its branch
// would land in that repo, with that repo's code.
func TestPublishRefusesAWorktreeWhoseOriginIsAnotherRepo(t *testing.T) {
	p, tr, host, pushes := setup(t)
	p.cfg.GitHubRepo = "acme/core-services"
	dir := worktreeOf(t, "git@github-personal:DesiPwr/agenticforeman.git")
	_, err := p.Publish(context.Background(), ticket, Work{Dir: dir, Branch: "afm/dev-27"})
	if !errors.Is(err, github.ErrWrongRemote) {
		t.Fatalf("Publish = %v, want ErrWrongRemote", err)
	}
	for _, want := range []string{"DEV-27", "acme/core-services", "DesiPwr/agenticforeman"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
	if len(*pushes) != 0 || len(host.created) != 0 || len(tr.moves) != 0 {
		t.Errorf("pushes %v, PRs %v, moves %v from the wrong repo, want none", *pushes, host.created, tr.moves)
	}
}

func TestPublishPushesAWorktreeOfTheRunsRepo(t *testing.T) {
	p, _, _, pushes := setup(t)
	p.cfg.GitHubRepo = "acme/core-services"
	dir := worktreeOf(t, "https://github.com/acme/core-services.git")
	if _, err := p.Publish(context.Background(), ticket, Work{Dir: dir, Branch: "afm/dev-27"}); err != nil || len(*pushes) != 1 {
		t.Fatalf("Publish = %v with pushes %v, want one push", err, *pushes)
	}
}

// worktreeOf is a git repo whose origin is url.
func worktreeOf(t *testing.T, url string) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", url}} {
		//nolint:gosec // G204: the test's own git arguments.
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}
