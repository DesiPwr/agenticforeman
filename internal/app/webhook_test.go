package app

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/notify"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// webhookFake is a webhook on a fake clock: the pacer's sleeps pass at
// once and move the clock on, and each post is recorded with its time and
// answered with the next of answers, then nil.
type webhookFake struct {
	mu      sync.Mutex
	clock   time.Duration
	texts   []string
	times   []time.Duration
	answers []error
	block   chan struct{} // when set, a post waits for it to close
}

func (h *webhookFake) sleep(_ context.Context, d time.Duration) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clock += d
	return nil
}

func (h *webhookFake) post(_ context.Context, _, text string) error {
	if h.block != nil {
		<-h.block
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.texts = append(h.texts, text)
	h.times = append(h.times, h.clock)
	if len(h.answers) == 0 {
		return nil
	}
	err := h.answers[0]
	h.answers = h.answers[1:]
	return err
}

// withWebhook points f's pack at a webhook and its posts at h.
func withWebhook(f *backendFixture, h *webhookFake) {
	f.b.cfg.Pack.Review.Webhook = "https://chat.example/space"
	f.b.cfg.Notify = h.post
	f.b.hooks = notify.NewPacer(func(ctx context.Context, url, text string) error { return f.b.cfg.Notify(ctx, url, text) }, h.sleep)
}

// moreReviews adds n pull requests waiting on review to f's run, as
// DEV-40 on.
func moreReviews(t *testing.T, f *backendFixture, n int) {
	t.Helper()
	for i := range n {
		pr := 40 + i
		key := fmt.Sprintf("DEV-%d", pr)
		if err := f.st.SaveTicket(context.Background(), store.Ticket{RunID: f.run.ID, Key: key, State: scheduler.StateReview,
			Branch: "afm/" + strings.ToLower(key), PR: pr}); err != nil {
			t.Fatal(err)
		}
		f.prs.pulls[pr] = github.Pull{Number: pr, State: github.Open, HeadSHA: fmt.Sprint("sha", pr), BaseRef: "main",
			Author: "afm-bot", URL: fmt.Sprintf("https://github.com/o/r/pull/%d", pr), MergeState: "blocked"}
		f.prs.setDecision(pr, "REVIEW_REQUIRED")
	}
}

func notified(t *testing.T, f *backendFixture, key string) bool {
	t.Helper()
	waits, err := f.st.PRWaits(context.Background(), f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return waits[key].Notified
}

func TestWaitsArePostedToTheWebhookASecondApart(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	moreReviews(t, f, 4)
	h := &webhookFake{}
	withWebhook(f, h)
	if err := f.b.watchPRs(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.b.hooks.Wait()
	want := []time.Duration{0, time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second}
	if !slices.Equal(h.times, want) {
		t.Fatalf("posted at %v, want %v", h.times, want)
	}
	for _, k := range []string{"DEV-28", "DEV-40", "DEV-41", "DEV-42", "DEV-43"} {
		if !notified(t, f, k) {
			t.Errorf("%s is not marked told", k)
		}
	}
}

func TestA429IsPostedAgainAfterItsRetryAfterAndMarked(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	h := &webhookFake{answers: []error{&notify.RateLimitError{Status: "429 Too Many Requests", RetryAfter: 6 * time.Second}}}
	withWebhook(f, h)
	ctx := context.Background()
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	f.b.hooks.Wait()
	if want := []time.Duration{0, 6 * time.Second}; !slices.Equal(h.times, want) {
		t.Fatalf("posted at %v, want %v", h.times, want)
	}
	if !notified(t, f, "DEV-28") {
		t.Fatal("the wait is not marked told")
	}
}

func TestA429EveryTimeLeavesTheWaitUntoldAndLoggedOnce(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	var logged strings.Builder
	f.b.cfg.Log = slog.New(slog.NewTextHandler(&logged, nil))
	limited := &notify.RateLimitError{Status: "429 Too Many Requests", RetryAfter: 5 * time.Second}
	h := &webhookFake{answers: []error{limited, limited, limited, limited}}
	withWebhook(f, h)
	ctx := context.Background()
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	f.b.hooks.Wait()
	if len(h.texts) != 4 {
		t.Fatalf("posted %d times, want the first and three retries", len(h.texts))
	}
	if notified(t, f, "DEV-28") {
		t.Fatal("a wait the webhook never took is marked told")
	}
	if n := strings.Count(logged.String(), "429 Too Many Requests"); n != 1 {
		t.Fatalf("logged the 429 %d times, want once:\n%s", n, logged.String())
	}
	// The next poll tells it again.
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	f.b.hooks.Wait()
	if len(h.texts) != 5 || !notified(t, f, "DEV-28") {
		t.Fatalf("posted %d times, told %v; want the next poll to tell it", len(h.texts), notified(t, f, "DEV-28"))
	}
}

func TestAStuckPostBlocksNeitherPollingNorTheInbox(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	h := &webhookFake{block: make(chan struct{})}
	withWebhook(f, h)
	ctx := context.Background()
	done := make(chan error, 1)
	go func() {
		if err := f.b.watchPRs(ctx); err != nil {
			done <- err
			return
		}
		// A second poll while the first post is stuck queues nothing twice.
		done <- f.b.watchPRs(ctx)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("polling waited on the webhook")
	}
	if items := dev28Items(t, f); len(items) != 1 {
		t.Fatalf("inbox items = %+v, want the review item", items)
	}
	close(h.block)
	f.b.hooks.Wait()
	if len(h.texts) != 1 || !notified(t, f, "DEV-28") {
		t.Fatalf("posted %v, want it once and marked", h.texts)
	}
}

// readyToMerge makes #8 approved and clean.
func readyToMerge(_ *testing.T, h *hookFixture) {
	h.prs.mu.Lock()
	h.prs.approval = github.Approval{Approvers: []string{"ann"}}
	p := h.prs.pulls[8]
	p.MergeState = "clean"
	h.prs.pulls[8] = p
	h.prs.mu.Unlock()
	h.prs.setDecision(8, "APPROVED")
}

// holdDEV28 holds DEV-28 with #8 open.
func holdDEV28(t *testing.T, h *hookFixture) {
	t.Helper()
	if err := h.st.SaveTicket(context.Background(), store.Ticket{RunID: h.run.ID, Key: "DEV-28", State: scheduler.StateHeld,
		Branch: "afm/dev-28", PR: 8}); err != nil {
		t.Fatal(err)
	}
}

// Afm posted "ready to merge" and "held" to a chat space that is only for
// asking people to approve pull requests. Every wait but a green one on
// review required stays in the inbox and is not posted.
func TestNoWaitButAnApprovalIsPosted(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		set   func(*testing.T, *hookFixture)
		inbox string // the kind of the inbox item, which stays
	}{
		{"ready to merge", readyToMerge, "merge"},
		{"held", holdDEV28, "held"},
		{"CI failed", func(_ *testing.T, h *hookFixture) {
			h.setChecks("sha8", github.Checks{Total: 24, Failing: []string{"lint"}})
		}, "ci"},
		{"changes requested", func(_ *testing.T, h *hookFixture) { h.prs.setDecision(8, "CHANGES_REQUESTED") }, "review"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHookFixture(t)
			tt.set(t, h)
			for range 2 {
				if sent := h.poll(t); len(sent) != 0 {
					t.Fatalf("sent %v, want nothing", sent)
				}
			}
			if items := dev28Items(t, h.backendFixture); len(items) != 1 || items[0].Kind != tt.inbox {
				t.Fatalf("inbox items = %+v, want one %s item", items, tt.inbox)
			}
		})
	}
}

func TestAGreenPullRequestWaitingOnReviewRequiredIsPostedOnce(t *testing.T) {
	t.Parallel()
	h := newHookFixture(t)
	h.setChecks("sha8", github.Checks{Total: 24})
	for range 2 {
		if sent := h.poll(t); len(sent) != 1 || !strings.Contains(sent[0], "waits on review: approval on GitHub") {
			t.Fatalf("sent %v, want it posted once", sent)
		}
	}
}
