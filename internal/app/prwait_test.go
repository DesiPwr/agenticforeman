package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/notify"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// reviewFixture is the backend fixture with DEV-28's pull request #8
// waiting on its first review, opened by afm-bot onto main, and DEV-31
// done, so #8 is the only pull request open.
func reviewFixture(t *testing.T) *backendFixture {
	t.Helper()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-31", State: scheduler.StateDone, Branch: "afm/dev-31", PR: 10}); err != nil {
		t.Fatal(err)
	}
	f.prs.approval = github.Approval{}
	f.prs.pulls[8] = github.Pull{Number: 8, State: github.Open, HeadSHA: "sha8", BaseRef: "main", Author: "afm-bot",
		URL: "https://github.com/o/r/pull/8", Title: "feat: merges (DEV-28)", MergeState: "blocked"}
	f.prs.files = map[int][]string{8: {"internal/a.go", "README.md"}}
	f.prs.setDecision(8, "REVIEW_REQUIRED")
	return f
}

// dev28Items are the inbox's items about DEV-28.
func dev28Items(t *testing.T, f *backendFixture) []api.InboxItem {
	t.Helper()
	items, err := f.b.Inbox(context.Background(), api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(items, func(it api.InboxItem) bool { return it.Ticket != "DEV-28" })
}

func TestAPullRequestNeedingReviewMakesOneInboxItemThatClearsOnApproval(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	items := dev28Items(t, f)
	if len(items) != 1 {
		t.Fatalf("inbox items for DEV-28 = %+v, want one", items)
	}
	it := items[0]
	if it.Kind != "review" || it.PR != 8 || it.URL != "https://github.com/o/r/pull/8" || it.Since == nil ||
		!strings.Contains(it.Reason, "approval on GitHub") || !strings.Contains(it.Text, "#8") {
		t.Fatalf("review item = %+v", it)
	}
	again := dev28Items(t, f)
	if len(again) != 1 || !again[0].Since.Equal(*it.Since) {
		t.Fatalf("read again = %+v, want the same item since %v", again, it.Since)
	}

	// The epic's needs-me counts it too.
	need := epicNeeds(t, f)
	if i := slices.IndexFunc(need.Items, func(n api.NeedItem) bool { return n.Kind == api.NeedReview }); i < 0 ||
		need.Items[i].PR != 8 || need.Items[i].URL == "" || need.Items[i].Since == nil {
		t.Fatalf("needs me = %+v, want #8 waiting on review", need)
	}

	// One approval, but GitHub's branch rules want another review: it
	// still waits on review, from when it first did.
	f.prs.approval = github.Approval{Approvers: []string{"ann"}}
	items = dev28Items(t, f)
	if len(items) != 1 || items[0].Kind != "review" || !strings.Contains(items[0].Reason, "another approval") ||
		!items[0].Since.Equal(*it.Since) {
		t.Fatalf("approved once, rules want more: items = %+v, want the same review item", items)
	}
	if need := epicNeeds(t, f); !slices.ContainsFunc(need.Items, func(n api.NeedItem) bool { return n.Kind == api.NeedReview }) {
		t.Errorf("approved once, rules want more: needs me = %+v, want it waiting on review", need)
	}
	// GitHub approves it, but its rules still hold it for another reason:
	// no one needs to do a thing.
	f.prs.setDecision(8, "APPROVED")
	if items := dev28Items(t, f); len(items) != 0 {
		t.Fatalf("approved and waiting on GitHub: items = %+v, want none", items)
	}
	// Approved and clean: ready to merge, which a person does.
	p := f.prs.pulls[8]
	p.MergeState = "clean"
	f.prs.pulls[8] = p
	items = dev28Items(t, f)
	if len(items) != 1 || items[0].Kind != "merge" || items[0].URL == "" || items[0].Since == nil {
		t.Fatalf("approved and green: items = %+v, want one ready to merge", items)
	}
	if need := epicNeeds(t, f); slices.ContainsFunc(need.Items, func(n api.NeedItem) bool { return n.Kind == api.NeedReview }) {
		t.Errorf("needs me = %+v still waits on review", need)
	}
}

// A held ticket's pull request names its link and since when it waits.
func TestAHeldTicketsPullRequestSaysItsLinkAndSince(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-28", State: scheduler.StateHeld, Branch: "afm/dev-28", PR: 8}); err != nil {
		t.Fatal(err)
	}
	items := dev28Items(t, f)
	if len(items) != 1 || items[0].Kind != "held" || items[0].URL != "https://github.com/o/r/pull/8" || items[0].Since == nil {
		t.Fatalf("held item = %+v", items)
	}
}

func epicNeeds(t *testing.T, f *backendFixture) api.NeedsMe {
	t.Helper()
	ctx := context.Background()
	runs, err := f.st.EpicRuns(ctx, f.run.Epic)
	if err != nil {
		t.Fatal(err)
	}
	n, err := f.b.needsMe(ctx, api.Epic{EpicRow: api.EpicRow{Epic: f.run.Epic}}, runs)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAfterTheWaitAfmAsksTheCodeOwnersOnce(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	ctx := context.Background()
	f.prs.owners = "* @carol\n*.go @ann @org/backend @afm-bot\n"
	now := time.Now()
	f.b.cfg.Now = func() time.Time { return now }
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.prs.askedOf(); len(got) != 0 {
		t.Fatalf("asked %v before the wait", got)
	}
	now = now.Add(2*time.Hour + time.Minute)
	for range 2 {
		if err := f.b.watchPRs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// afm-bot opened it, so cannot be asked.
	if got, want := f.prs.askedOf(), []string{"#8 users=ann,carol teams=backend"}; !slices.Equal(got, want) {
		t.Fatalf("asked %v, want %v once", got, want)
	}
	items := dev28Items(t, f)
	if len(items) != 1 || !slices.Equal(items[0].Asked, []string{"ann", "org/backend", "carol"}) || items[0].AskedAt == nil ||
		!strings.Contains(items[0].Text, "afm asked ann, org/backend, carol") {
		t.Fatalf("item = %+v, want whom afm asked and when", items)
	}
}

// The review's case: one approval that the branch rules do not count as
// enough (a second approval, or a code owner's, is wanted).
func TestAfterTheWaitAfmAsksReviewersWhenOneApprovalIsNotEnough(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	ctx := context.Background()
	f.prs.approval = github.Approval{Approvers: []string{"ann"}}
	f.prs.owners = "* @carol\n"
	now := time.Now().Add(2*time.Hour + time.Minute)
	f.b.cfg.Now = func() time.Time { return now }
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	if got, want := f.prs.askedOf(), []string{"#8 users=carol teams="}; !slices.Equal(got, want) {
		t.Fatalf("asked %v, want %v", got, want)
	}
}

func TestWithNoCodeOwnersAfmAsksTheListedReviewersAfterTheSetWait(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	ctx := context.Background()
	f.b.cfg.Pack.Review.Wait = 5 * time.Hour
	f.b.cfg.Pack.Review.Reviewers = []string{"dave"}
	// The run's options, a project's included, come before the pack.
	body, err := json.Marshal(api.RunOptions{ReviewWait: 30 * time.Minute, AskReviewers: []string{"erin", "org/qa"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRunStart(ctx, f.run.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(31 * time.Minute)
	f.b.cfg.Now = func() time.Time { return now }
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	if got, want := f.prs.askedOf(), []string{"#8 users=erin teams=qa"}; !slices.Equal(got, want) {
		t.Fatalf("asked %v, want %v", got, want)
	}
}

// hookFixture is reviewFixture with a webhook set; sent is what it was
// posted so far, after poll has watched the pull requests once.
type hookFixture struct {
	*backendFixture
	mu   sync.Mutex
	sent []string
}

func newHookFixture(t *testing.T) *hookFixture {
	t.Helper()
	h := &hookFixture{backendFixture: reviewFixture(t)}
	h.b.cfg.Notify = func(_ context.Context, _, text string) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.sent = append(h.sent, text)
		return nil
	}
	h.b.hooks = notify.NewPacer(h.b.cfg.Notify, (&webhookFake{}).sleep)
	h.b.cfg.Pack.Review.Webhook = "https://hooks.example/x"
	return h
}

// poll watches the pull requests once and returns all posted so far.
func (h *hookFixture) poll(t *testing.T) []string {
	t.Helper()
	if err := h.b.watchPRs(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.b.hooks.Wait()
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.sent)
}

func (h *hookFixture) setChecks(sha string, c github.Checks) {
	h.prs.mu.Lock()
	defer h.prs.mu.Unlock()
	if h.prs.checks == nil {
		h.prs.checks = map[string]github.Checks{}
	}
	h.prs.checks[sha] = c
}

// push moves #8 to a new head, as a CI fix or a base merge does.
func (h *hookFixture) push(sha string) {
	h.prs.mu.Lock()
	defer h.prs.mu.Unlock()
	p := h.prs.pulls[8]
	p.HeadSHA, p.MergeState = sha, "blocked"
	h.prs.pulls[8] = p
}

// wantCIItem fails unless DEV-28's one inbox item waits on CI saying why,
// and the needs-me has no review for a person.
func wantCIItem(t *testing.T, f *backendFixture, why string) {
	t.Helper()
	items := dev28Items(t, f)
	if len(items) != 1 || items[0].Kind != "ci" || !strings.Contains(items[0].Text, why) || !strings.Contains(items[0].Reason, why) {
		t.Fatalf("items = %+v, want one waiting on CI: %s", items, why)
	}
	if need := epicNeeds(t, f); slices.ContainsFunc(need.Items, func(n api.NeedItem) bool { return n.PR == 8 }) {
		t.Fatalf("needs me = %+v, want #8 not waiting on a person", need)
	}
}

func TestAPullRequestIsPostedForApprovalOnlyOnceItsCIPasses(t *testing.T) {
	t.Parallel()
	h := newHookFixture(t)
	h.setChecks("sha8", github.Checks{Total: 24, Pending: 1})
	for range 2 {
		if sent := h.poll(t); len(sent) != 0 {
			t.Fatalf("CI running: sent %v, want nothing", sent)
		}
	}
	wantCIItem(t, h.backendFixture, "CI running (1 of 24 checks)")
	h.setChecks("sha8", github.Checks{Total: 24})
	sent := h.poll(t)
	if len(sent) != 1 || !strings.Contains(sent[0], "waits on review: approval on GitHub") || strings.Contains(sent[0], "CI") ||
		strings.Contains(sent[0], "again") {
		t.Fatalf("CI passed: sent %v, want it posted for approval once", sent)
	}
	if items := dev28Items(t, h.backendFixture); len(items) != 1 || items[0].Kind != "review" {
		t.Fatalf("CI passed: items = %+v, want it waiting on review", items)
	}
}

func TestAPullRequestWhoseCIFailsIsNotPostedUntilGreen(t *testing.T) {
	t.Parallel()
	h := newHookFixture(t)
	h.setChecks("sha8", github.Checks{Total: 24, Failing: []string{"utils"}})
	if sent := h.poll(t); len(sent) != 0 {
		t.Fatalf("CI failed: sent %v, want nothing", sent)
	}
	wantCIItem(t, h.backendFixture, "CI failed: utils")
	// The builder's fix: a new head, CI not yet reporting, then running.
	h.push("sha8b")
	h.setChecks("sha8b", github.Checks{})
	if sent := h.poll(t); len(sent) != 0 {
		t.Fatalf("fix pushed, no CI yet: sent %v, want nothing", sent)
	}
	wantCIItem(t, h.backendFixture, "no CI has run")
	h.setChecks("sha8b", github.Checks{Total: 24, Pending: 3})
	if sent := h.poll(t); len(sent) != 0 {
		t.Fatalf("fix pushed, CI running: sent %v, want nothing", sent)
	}
	h.setChecks("sha8b", github.Checks{Total: 24})
	if sent := h.poll(t); len(sent) != 1 || !strings.Contains(sent[0], "approval on GitHub") {
		t.Fatalf("green: sent %v, want it posted once", sent)
	}
}

func TestAPullRequestWithAMustFixFromAfmIsNotPosted(t *testing.T) {
	t.Parallel()
	h := newHookFixture(t)
	h.event(t, review.EventReviewFindings, "DEV-28",
		`{"round":0,"findings":[{"severity":"must-fix","file":"api.go","line":9,"summary":"no test"}]}`)
	if sent := h.poll(t); len(sent) != 0 {
		t.Fatalf("a must-fix open: sent %v, want nothing", sent)
	}
	wantCIItem(t, h.backendFixture, "1 must-fix finding")
	h.event(t, review.EventReviewFindings, "DEV-28", `{"round":1,"findings":[]}`)
	if sent := h.poll(t); len(sent) != 1 || !strings.Contains(sent[0], "approval on GitHub") {
		t.Fatalf("review clean: sent %v, want it posted once", sent)
	}
}

// A pull request approved, then pushed to on a repo that dismisses stale
// approvals. It is posted again once its new head is green, saying it needs
// approving again.
func TestARepushedApprovedPullRequestIsPostedAgainOnceGreen(t *testing.T) {
	t.Parallel()
	h := newHookFixture(t)
	if sent := h.poll(t); len(sent) != 1 {
		t.Fatalf("sent %v, want it posted for approval", sent)
	}
	h.prs.mu.Lock()
	h.prs.approval = github.Approval{Approvers: []string{"ann"}}
	h.prs.mu.Unlock()
	h.prs.setDecision(8, "APPROVED")

	// A CI fix: GitHub dismisses ann's approval; CI runs on the new head.
	h.push("sha8b")
	h.prs.mu.Lock()
	h.prs.approval = github.Approval{Dismissed: []string{"ann"}}
	h.prs.mu.Unlock()
	h.prs.setDecision(8, "REVIEW_REQUIRED")
	h.setChecks("sha8b", github.Checks{Total: 24, Pending: 24})
	if sent := h.poll(t); len(sent) != 1 {
		t.Fatalf("pushed, CI running: sent %v, want nothing new", sent)
	}
	h.setChecks("sha8b", github.Checks{Total: 24})
	sent := h.poll(t)
	if len(sent) != 2 || !strings.Contains(sent[1], "needs approving again") || !strings.Contains(sent[1], "approval by ann was dismissed") {
		t.Fatalf("green again: sent %v, want it posted once more, needing approving again", sent)
	}
	if again := h.poll(t); len(again) != 2 {
		t.Fatalf("sent %v, want it posted once", again)
	}

	// A base merge whose CI is green before afm looks again: still posted
	// once more, as its head moved.
	h.push("sha8c")
	sent = h.poll(t)
	if len(sent) != 3 || !strings.Contains(sent[2], "needs approving again") {
		t.Fatalf("pushed and green between looks: sent %v, want it posted once more", sent)
	}
}

func TestAfmAsksReviewersOnlyOnceCIPasses(t *testing.T) {
	t.Parallel()
	h := newHookFixture(t)
	h.prs.owners = "* @carol\n"
	now := time.Now().Add(3 * time.Hour)
	h.b.cfg.Now = func() time.Time { return now }
	h.setChecks("sha8", github.Checks{Total: 24, Pending: 1})
	h.poll(t)
	if got := h.prs.askedOf(); len(got) != 0 {
		t.Fatalf("CI running: asked %v, want no one", got)
	}
	h.setChecks("sha8", github.Checks{Total: 24, Failing: []string{"lint"}})
	h.poll(t)
	if got := h.prs.askedOf(); len(got) != 0 {
		t.Fatalf("CI failed: asked %v, want no one", got)
	}
	h.setChecks("sha8", github.Checks{Total: 24})
	h.poll(t)
	if got, want := h.prs.askedOf(), []string{"#8 users=carol teams="}; !slices.Equal(got, want) {
		t.Fatalf("CI passed: asked %v, want %v", got, want)
	}
}

func TestAWebhookGetsEachItemOnceOnlyWhenOneIsSet(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	ctx := context.Background()
	var mu sync.Mutex
	var sent []string
	f.b.cfg.Notify = func(_ context.Context, url, text string) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, url+" "+text)
		return nil
	}
	// Posts are queued; each poll below waits for the queue to empty.
	f.b.hooks = notify.NewPacer(f.b.cfg.Notify, (&webhookFake{}).sleep)
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	f.b.hooks.Wait()
	if len(sent) != 0 {
		t.Fatalf("no webhook set, yet sent %v", sent)
	}
	f.b.cfg.Pack.Review.Webhook = "https://hooks.example/x"
	for range 2 {
		if err := f.b.watchPRs(ctx); err != nil {
			t.Fatal(err)
		}
		f.b.hooks.Wait()
	}
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "https://hooks.example/x ") ||
		!strings.Contains(sent[0], "DEV-28") || !strings.Contains(sent[0], "https://github.com/o/r/pull/8") {
		t.Fatalf("sent %v, want the review item once", sent)
	}
}
