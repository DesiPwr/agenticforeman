package githubtracker

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func TestLinkBlocksOnceAndUnlinks(t *testing.T) {
	t.Parallel()
	f := newFake()
	a := f.add(fakeIssue{title: "A"})
	b := f.add(fakeIssue{title: "B"})
	tr := newTracker(t, f)
	ctx := context.Background()
	for range 2 {
		if err := tr.Link(ctx, tr.Key(a), tr.Key(b), tracker.LinkBlocks); err != nil {
			t.Fatalf("Link: %v", err)
		}
	}
	if !slices.Equal(f.issue(b).blockedBy, []int{a}) || f.count("POST repos/o/r/issues/2/dependencies") != 1 {
		t.Fatalf("B blocked by %v after %v; want A, written once", f.issue(b).blockedBy, f.calls)
	}
	for range 2 {
		if err := tr.Unlink(ctx, tr.Key(a), tr.Key(b), tracker.LinkBlocks); err != nil {
			t.Fatalf("Unlink: %v", err)
		}
	}
	if len(f.issue(b).blockedBy) != 0 || f.count("DELETE") != 1 {
		t.Errorf("B blocked by %v after %v; want none, deleted once", f.issue(b).blockedBy, f.calls)
	}
}

func TestLinkRelatesCommentsOnBothOnce(t *testing.T) {
	t.Parallel()
	f := newFake()
	a := f.add(fakeIssue{title: "A"})
	b := f.add(fakeIssue{title: "B"})
	f.comments = []fakeComment{{id: 1, issue: b, body: relatedBody(a)}}
	tr := newTracker(t, f)
	ctx := context.Background()
	for range 2 {
		if err := tr.Link(ctx, tr.Key(a), tr.Key(b), tracker.LinkRelates); err != nil {
			t.Fatalf("Link: %v", err)
		}
	}
	var bodies []string
	for _, c := range f.comments {
		bodies = append(bodies, c.body)
	}
	if !slices.Equal(bodies, []string{relatedBody(a), relatedBody(b)}) {
		t.Fatalf("comments = %q; want one on each naming the other", bodies)
	}
	if err := tr.Unlink(ctx, tr.Key(b), tr.Key(a), tracker.LinkRelates); err != nil {
		t.Fatalf("Unlink: %v", err)
	}
	if len(f.comments) != 0 {
		t.Errorf("comments left: %+v", f.comments)
	}
}

func TestLinkRefuses(t *testing.T) {
	t.Parallel()
	f := newFake()
	a := f.add(fakeIssue{title: "A"})
	b := f.add(fakeIssue{title: "B"})
	tr := newTracker(t, f)
	ctx := context.Background()
	if err := tr.Link(ctx, tr.Key(a), tr.Key(a), tracker.LinkBlocks); err == nil {
		t.Error("a ticket linked to itself")
	}
	if err := tr.Link(ctx, tr.Key(a), tr.Key(b), "duplicates"); err == nil {
		t.Error("an unknown link kind was written")
	}
	if err := tr.Unlink(ctx, tr.Key(a), tr.Key(b), "duplicates"); err == nil {
		t.Error("an unknown link kind was unlinked")
	}
	if err := tr.Link(ctx, tr.Key(a), "AFM-9", tracker.LinkRelates); err == nil {
		t.Error("linked to a missing ticket")
	}
}

// A blocker in another repository is named owner/name#number, as no key
// of this tracker names it.
func TestABlockerElsewhereIsNamedByItsRepository(t *testing.T) {
	t.Parallel()
	tr := newTracker(t, newFake())
	is := issue{Number: 4, RepositoryURL: "https://api.github.com/repos/other/lib"}
	if got := tr.keyOf(is); got != "other/lib#4" {
		t.Errorf("keyOf = %q", got)
	}
	is.RepositoryURL = "https://api.github.com/repos/O/R"
	if got := tr.keyOf(is); got != "AFM-4" {
		t.Errorf("keyOf in the same repo, another case = %q", got)
	}
	if got := tr.keyOfURL("https://api.github.com/repos/other/lib/issues/4"); got != "" {
		t.Errorf("keyOfURL elsewhere = %q", got)
	}
}
