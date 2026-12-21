package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// feedItemOf is the feed's item id, failing when the feed has none.
func feedItemOf(t *testing.T, b *backend, id string) api.FeedItem {
	t.Helper()
	f, err := b.Feed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(f.Items, func(it api.FeedItem) bool { return it.ID == id })
	if i < 0 {
		var ids []string
		for _, it := range f.Items {
			ids = append(ids, it.ID)
		}
		t.Fatalf("no %s in the feed: %v", id, ids)
	}
	return f.Items[i]
}

func inFeed(t *testing.T, b *backend, id string) bool {
	t.Helper()
	f, err := b.Feed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(f.Items, func(it api.FeedItem) bool { return it.ID == id })
}

// Choosing applied on an answer its run never applied marks it applied,
// with the note of what was done, and the item leaves the feed.
func TestTakingAppliedMarksTheAnswerApplied(t *testing.T) {
	t.Parallel()
	k := newEveryKind(t)
	ctx := context.Background()
	id := fmt.Sprintf("answer_not_applied:%d", k.notApplied)
	if _, err := k.b.TakeFeedOption(ctx, feedItemOf(t, k.b, id), "applied", "set it by hand", "n"); err != nil {
		t.Fatal(err)
	}
	d, err := k.st.PersonDecisionByID(ctx, k.notApplied)
	if err != nil || d.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, %v; want it applied", d, err)
	}
	if inFeed(t, k.b, id) {
		t.Error("the item is still in the feed")
	}
}

// Choosing a decision's option answers it as afm decide does.
func TestTakingADecisionOptionAnswersIt(t *testing.T) {
	t.Parallel()
	k := newEveryKind(t)
	ctx := context.Background()
	id := fmt.Sprintf("decision:%d", k.decision)
	res, err := k.b.TakeFeedOption(ctx, feedItemOf(t, k.b, id), "2", "as recommended", "n")
	if err != nil {
		t.Fatal(err)
	}
	d, err := k.st.PersonDecisionByID(ctx, k.decision)
	if err != nil || d.Answer != 2 || d.Note != "as recommended" || d.AnsweredBy != "n" {
		t.Fatalf("decision = %+v, %v; want option 2 answered by n with the note", d, err)
	}
	if !strings.Contains(res, "option 2") || inFeed(t, k.b, id) {
		t.Errorf("result %q; want it said, and the item gone", res)
	}
}

// Rejecting a plan rejects it as afm plan --reject does.
func TestTakingAPlanOptionRejectsIt(t *testing.T) {
	t.Parallel()
	k := newEveryKind(t)
	id := fmt.Sprintf("plan:%d", k.plan.ID)
	if _, err := k.b.TakeFeedOption(context.Background(), feedItemOf(t, k.b, id), "reject", "wrong epic", "n"); err != nil {
		t.Fatal(err)
	}
	if inFeed(t, k.b, id) {
		t.Error("the rejected plan still waits in the feed")
	}
}

// Dismissing a held ticket or a stopped filing is afm inbox dismiss.
func TestTakingDismissClearsTheItem(t *testing.T) {
	t.Parallel()
	k := newEveryKind(t)
	for _, id := range []string{fmt.Sprintf("held:%d:DEV-32", k.run.ID), fmt.Sprintf("tracker:%d", k.run.ID)} {
		if _, err := k.b.TakeFeedOption(context.Background(), feedItemOf(t, k.b, id), "dismiss", "seen it", "n"); err != nil {
			t.Fatalf("dismiss %s: %v", id, err)
		}
		if inFeed(t, k.b, id) {
			t.Errorf("%s is still in the feed once dismissed", id)
		}
	}
}

// Resuming a held ticket is afm resume: one that still waits for a person
// is refused with why, as the CLI is.
func TestTakingResumeIsAfmResume(t *testing.T) {
	t.Parallel()
	k := newEveryKind(t)
	it := feedItemOf(t, k.b, fmt.Sprintf("stalled:%d:DEV-33", k.run.ID))
	_, err := k.b.TakeFeedOption(context.Background(), it, "resume", "", "n")
	_, cli := k.b.Resume(context.Background(), api.RunRef(k.run.ID), "DEV-33", api.ResumeOptions{By: "n"})
	if (err == nil) != (cli == nil) && !errors.Is(cli, api.ErrConflict) {
		t.Errorf("feed resume = %v, afm resume = %v; want the same", err, cli)
	}
}

// Replying to a builder's question sends it as afm say does, and answers
// the question.
func TestTakingReplySendsItToTheAgent(t *testing.T) {
	t.Parallel()
	k := newEveryKind(t)
	ctx := context.Background()
	id := fmt.Sprintf("question:%d", k.question)
	_, err := k.b.TakeFeedOption(ctx, feedItemOf(t, k.b, id), "reply", "postgres", "n")
	if err != nil && !errors.Is(err, api.ErrConflict) {
		t.Fatal(err)
	}
	ms, lerr := k.st.ListMessages(ctx, k.run.ID)
	if lerr != nil {
		t.Fatal(lerr)
	}
	sent := slices.ContainsFunc(ms, func(m store.Message) bool { return m.To == "builder-DEV-29" && m.Body == "postgres" })
	switch {
	case err == nil && (!sent || inFeed(t, k.b, id)):
		t.Errorf("sent = %v; want the reply sent and the question answered", sent)
	case err != nil && (sent || !inFeed(t, k.b, id)):
		t.Errorf("a refused reply (%v) sent %v; want nothing sent and the question kept", err, sent)
	}
}

// Asking for an approval asks the typed person on GitHub, as afm approval
// request does.
func TestTakingAskRequestsAnApproval(t *testing.T) {
	t.Parallel()
	k := newEveryKind(t)
	it := feedItemOf(t, k.b, fmt.Sprintf("review:%d:DEV-28", k.run.ID))
	if _, err := k.b.TakeFeedOption(context.Background(), it, "ask", "octocat", "n"); err != nil {
		t.Fatal(err)
	}
	k.prs.mu.Lock()
	defer k.prs.mu.Unlock()
	if !slices.Contains(k.prs.reviews, "#8 octocat") {
		t.Errorf("reviews asked = %v, want #8 of octocat", k.prs.reviews)
	}
}

// Merging is afm merge.
func TestTakingMergeMergesThePullRequest(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	f.prs.set(func(p *fakePRs) { p.approval = github.Approval{} })
	it := api.FeedItem{ID: fmt.Sprintf("merge:%d:DEV-28", f.run.ID), Kind: "merge", Run: f.run.ID, Ticket: "DEV-28", PR: 8}
	res, err := f.b.TakeFeedOption(context.Background(), it, "merge", "", "n")
	if err != nil {
		t.Fatal(err)
	}
	f.prs.mu.Lock()
	defer f.prs.mu.Unlock()
	if !slices.Contains(f.prs.merges, 8) || !strings.Contains(res, "#8") {
		t.Errorf("merges = %v, result %q; want #8 merged", f.prs.merges, res)
	}
}

// Reclaiming space runs afm gc in the clone of the run's repo.
func TestTakingGCReclaimsInTheRunsRepo(t *testing.T) {
	t.Parallel()
	k := newEveryKind(t)
	ctx := context.Background()
	it := feedItemOf(t, k.b, fmt.Sprintf("low_disk:%d:DEV-40", k.run.ID))
	if _, err := k.b.TakeFeedOption(ctx, it, "gc", "", "n"); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("gc with no kept project of o/r = %v, want it refused saying so", err)
	}
	clone := t.TempDir()
	if _, err := k.b.CreateProject(ctx, api.Project{Name: "r", Options: api.RunOptions{Repo: clone, GitHubRepo: "o/r"}}); err != nil {
		t.Fatal(err)
	}
	res, err := k.b.TakeFeedOption(ctx, it, "gc", "", "n")
	// DEV-29 is building, so only DEV-7's leftovers go.
	if err != nil || k.gc.got.Repo != clone || res != "removed leftovers of DEV-7" {
		t.Errorf("gc = %q, %v with %+v; want it run in %s", res, err, k.gc.got, clone)
	}
}

func TestTakingAnOptionOfANoticeIsRefused(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	if _, err := f.b.TakeFeedOption(context.Background(), api.FeedItem{Kind: api.InboxGitHubLimit}, "x", "", "n"); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("err = %v, want invalid", err)
	}
}
