package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/notify"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// draftHookFixture is the hook fixture with #8 opened as a draft, as afm
// opens every pull request; readiedAtPost are the pull requests marked
// ready when each webhook post was made.
func draftHookFixture(t *testing.T) (*hookFixture, *[][]int) {
	t.Helper()
	h := newHookFixture(t)
	p := h.prs.pulls[8]
	p.Draft, p.MergeState = true, "draft"
	h.prs.pulls[8] = p
	var readiedAtPost [][]int
	post := h.b.cfg.Notify
	h.b.cfg.Notify = func(ctx context.Context, hook, text string) error {
		readied, _ := h.prs.marks()
		h.mu.Lock()
		readiedAtPost = append(readiedAtPost, readied)
		h.mu.Unlock()
		return post(ctx, hook, text)
	}
	h.b.hooks = notify.NewPacer(h.b.cfg.Notify, (&webhookFake{}).sleep)
	return h, &readiedAtPost
}

func TestADraftIsMarkedReadyOnlyOnceCIPassesAndThenTheWebhookIsTold(t *testing.T) {
	t.Parallel()
	h, readiedAtPost := draftHookFixture(t)
	h.setChecks("sha8", github.Checks{Total: 24, Pending: 2})
	if sent := h.poll(t); len(sent) != 0 {
		t.Fatalf("CI running: sent %v, want nothing", sent)
	}
	if readied, _ := h.prs.marks(); len(readied) != 0 {
		t.Fatalf("CI running: marked ready %v, want none", readied)
	}
	wantCIItem(t, h.backendFixture, "CI running (2 of 24 checks)")

	h.setChecks("sha8", github.Checks{Total: 24})
	// Reading the inbox marks nothing ready: only the sweep acts.
	wantCIItem(t, h.backendFixture, "afm marks it ready for review")
	if readied, _ := h.prs.marks(); len(readied) != 0 {
		t.Fatalf("inbox read: marked ready %v, want none", readied)
	}
	sent := h.poll(t)
	if readied, _ := h.prs.marks(); !slices.Equal(readied, []int{8}) {
		t.Fatalf("CI green: marked ready %v, want #8", readied)
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "approval on GitHub") {
		t.Fatalf("CI green: sent %v, want it posted for approval once", sent)
	}
	h.mu.Lock()
	at := slices.Clone(*readiedAtPost)
	h.mu.Unlock()
	if len(at) != 1 || !slices.Equal(at[0], []int{8}) {
		t.Fatalf("marked ready at each post = %v, want #8 marked before the post", at)
	}
	if items := dev28Items(t, h.backendFixture); len(items) != 1 || items[0].Kind != "review" {
		t.Fatalf("marked ready: items = %+v, want it waiting on review", items)
	}
	if sent := h.poll(t); len(sent) != 1 {
		t.Fatalf("polled again: sent %v, want no more", sent)
	}
	if readied, _ := h.prs.marks(); len(readied) != 1 {
		t.Fatalf("polled again: marked ready %v, want once", readied)
	}
}

func TestADraftWithAMustFixIsNotMarkedReady(t *testing.T) {
	t.Parallel()
	h, _ := draftHookFixture(t)
	h.event(t, review.EventReviewFindings, "DEV-28",
		`{"round":0,"findings":[{"severity":"must-fix","file":"api.go","line":9,"summary":"no test"}]}`)
	if sent := h.poll(t); len(sent) != 0 {
		t.Fatalf("a must-fix open: sent %v, want nothing", sent)
	}
	if readied, _ := h.prs.marks(); len(readied) != 0 {
		t.Fatalf("a must-fix open: marked ready %v, want none", readied)
	}
	h.event(t, review.EventReviewFindings, "DEV-28", `{"round":1,"findings":[]}`)
	if sent := h.poll(t); len(sent) != 1 {
		t.Fatalf("review clean: sent %v, want one post", sent)
	}
	if readied, _ := h.prs.marks(); !slices.Equal(readied, []int{8}) {
		t.Fatalf("review clean: marked ready %v, want #8", readied)
	}
}

// A draft closed without merging, its ticket left in review as in a stopped
// run, is never marked ready: GitHub would refuse it on every sweep.
func TestAClosedDraftIsNotMarkedReady(t *testing.T) {
	t.Parallel()
	h, _ := draftHookFixture(t)
	h.setChecks("sha8", github.Checks{Total: 24})
	p := h.prs.pulls[8]
	p.State = github.Closed
	h.prs.pulls[8] = p
	for range 2 {
		h.poll(t)
	}
	if readied, _ := h.prs.marks(); len(readied) != 0 {
		t.Fatalf("closed draft: marked ready %v, want none", readied)
	}
}

// A push to a ready pull request makes it a draft (ship does that); it is
// marked ready again only once its new head is green.
func TestARepushedDraftIsMarkedReadyAgainOnlyWhenGreenAgain(t *testing.T) {
	t.Parallel()
	h, _ := draftHookFixture(t)
	h.setChecks("sha8", github.Checks{Total: 24})
	h.poll(t)
	if err := h.prs.MarkDraft(context.Background(), 8); err != nil {
		t.Fatal(err)
	}
	h.push("sha8b")
	p := h.prs.pulls[8]
	p.MergeState = "draft"
	h.prs.pulls[8] = p
	h.setChecks("sha8b", github.Checks{Total: 24, Pending: 24})
	h.poll(t)
	if readied, _ := h.prs.marks(); !slices.Equal(readied, []int{8}) {
		t.Fatalf("pushed, CI running: marked ready %v, want only the first", readied)
	}
	h.setChecks("sha8b", github.Checks{Total: 24})
	h.poll(t)
	if readied, _ := h.prs.marks(); !slices.Equal(readied, []int{8, 8}) {
		t.Fatalf("pushed, CI green: marked ready %v, want it again", readied)
	}
}

// On server start, the open pull requests of a running epic whose CI is not
// green are converted to drafts; a green one and a draft are left alone.
func TestOnStartOpenPullRequestsWithoutGreenCIBecomeDrafts(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.prs.pulls[8] = github.Pull{Number: 8, State: github.Open, HeadSHA: "sha8", MergeState: "blocked"}
	f.prs.pulls[10] = github.Pull{Number: 10, State: github.Open, HeadSHA: "sha10", MergeState: "blocked"}
	f.prs.checks = map[string]github.Checks{"sha8": {Total: 3, Failing: []string{"lint"}}, "sha10": {Total: 3}}
	if err := f.b.draftUnsettled(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, drafted := f.prs.marks(); !slices.Equal(drafted, []int{8}) {
		t.Fatalf("drafted %v, want #8 only: #10 is green", drafted)
	}
	if err := f.b.draftUnsettled(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, drafted := f.prs.marks(); !slices.Equal(drafted, []int{8}) {
		t.Fatalf("started again: drafted %v, want #8 once: it is a draft now", drafted)
	}
}

// Where the repo has no drafts, start carries on and says so in the inbox.
func TestOnStartARepoWithoutDraftsIsWarnedOfNotFailed(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.prs.noDrafts = true
	f.prs.checks = map[string]github.Checks{"sha8": {Total: 3, Pending: 1}, "sha10": {Total: 3, Pending: 1}}
	if err := f.b.draftUnsettled(context.Background()); err != nil {
		t.Fatalf("no drafts = %v, want no error", err)
	}
	msgs, err := f.st.Inbox(context.Background(), f.run.ID, operator)
	if err != nil {
		t.Fatal(err)
	}
	n := slices.IndexFunc(msgs, func(m store.Message) bool { return strings.Contains(m.Body, "no draft pull requests") })
	if n < 0 || slices.ContainsFunc(msgs[n+1:], func(m store.Message) bool { return strings.Contains(m.Body, "no draft pull requests") }) {
		t.Fatalf("operator's inbox = %+v, want one warning about drafts", msgs)
	}
}
