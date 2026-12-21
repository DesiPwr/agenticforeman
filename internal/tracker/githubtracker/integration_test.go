//go:build integration

package githubtracker

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// This test writes to a real repository: it makes two issues, one blocking
// the other, moves, comments on, links and closes them, and leaves them
// closed. Name a scratch repository the operator's gh can write issues in:
// AFM_GITHUB_SCRATCH_REPO=owner/name go test -tags integration ./internal/tracker/githubtracker/

func liveTracker(t *testing.T) *Tracker {
	t.Helper()
	repo := os.Getenv("AFM_GITHUB_SCRATCH_REPO")
	if repo == "" {
		t.Skip("not run: AFM_GITHUB_SCRATCH_REPO is not set")
	}
	c, err := github.New(github.Config{Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	tr, err := New(c, Config{Repo: repo, Prefix: "IT", Statuses: []string{"Todo", "In Progress"}, Done: "Done", Closed: []string{"Won't Do"}})
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestLiveIssuesRoundTrip(t *testing.T) {
	ctx := context.Background()
	tr := liveTracker(t)
	stamp := time.Now().UTC().Format("20060102T150405")
	desc := "Made by afm's integration test.\n\n## Acceptance criteria\n\n* It reads back\n"
	blocker, err := tr.Create(ctx, tracker.NewTicket{Title: "afm it blocker " + stamp, Status: "Todo", Description: desc, Priority: 3})
	if err != nil {
		t.Fatalf("Create blocker: %v", err)
	}
	t.Cleanup(func() { _ = tr.MoveTo(ctx, blocker.Key, "Won't Do") })
	blocked, err := tr.Create(ctx, tracker.NewTicket{Title: "afm it blocked " + stamp, Status: "Todo", Description: desc, Parent: blocker.Key})
	if err != nil {
		t.Fatalf("Create blocked: %v", err)
	}
	t.Cleanup(func() { _ = tr.MoveTo(ctx, blocked.Key, "Won't Do") })
	if err := tr.Link(ctx, blocker.Key, blocked.Key, tracker.LinkBlocks); err != nil {
		t.Fatalf("Link blocks: %v", err)
	}
	if err := tr.Link(ctx, blocker.Key, blocked.Key, tracker.LinkRelates); err != nil {
		t.Fatalf("Link relates: %v", err)
	}
	set, err := tr.ListReady(ctx, tracker.Query{State: "Todo", Keys: []string{blocker.Key, blocked.Key}})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if !slices.ContainsFunc(set.Blocked, func(b tracker.Blocked) bool { return b.Key == blocked.Key }) {
		t.Errorf("%s is not blocked: %+v", blocked.Key, set)
	}
	if err := tr.Comment(ctx, blocked.Key, "afm it comment "+stamp); err != nil {
		t.Fatalf("Comment: %v", err)
	}
	if err := tr.MoveTo(ctx, blocked.Key, "In Progress"); err != nil {
		t.Fatalf("MoveTo In Progress: %v", err)
	}
	if err := tr.MoveTo(ctx, blocker.Key, "Done"); err != nil {
		t.Fatalf("MoveTo Done: %v", err)
	}
	if err := tr.Unlink(ctx, blocker.Key, blocked.Key, tracker.LinkBlocks); err != nil {
		t.Fatalf("Unlink: %v", err)
	}
}
