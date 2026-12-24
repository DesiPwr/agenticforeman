package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// pendingEditFixture keeps one criteria edit of DEV-30, met by a run that
// has since finished, and a tracker holding the ticket as it was.
func pendingEditFixture(t *testing.T) (*backendFixture, *fakeEditor, api.InboxItem) {
	t.Helper()
	f := newBackendFixture(t)
	ctx := context.Background()
	ed := &fakeEditor{tickets: map[string]tracker.Ticket{"DEV-30": {Key: "DEV-30", Description: bill20}}}
	f.b.cfg.Editor = func() (ticketEditor, error) { return ed, nil }
	if _, err := f.st.AddCriteriaEdit(ctx, store.CriteriaEdit{RunID: 1, Ticket: "DEV-30", Why: "the tracker said no",
		Add: []string{"Totals are rounded."}, Remove: []string{"Totals show in the footer."}}); err != nil {
		t.Fatal(err)
	}
	items := criteriaItemsOf(t, f.b)
	if len(items) != 1 {
		t.Fatalf("inbox = %+v, want the pending edit", items)
	}
	return f, ed, items[0]
}

// criteriaItemsOf are the pending criteria edits the latest inbox lists.
func criteriaItemsOf(t *testing.T, b *backend) []api.InboxItem {
	t.Helper()
	items, err := b.Inbox(context.Background(), api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(items, func(i api.InboxItem) bool { return i.Kind != api.InboxCriteriaEdit })
}

func TestAPendingCriteriaEditIsInTheInboxAndTheFeed(t *testing.T) {
	t.Parallel()
	f, _, it := pendingEditFixture(t)
	for _, want := range []string{"DEV-30", "Add: Totals are rounded.", "Remove: Totals show in the footer.", "the tracker said no",
		"afm inbox made ", "afm inbox retry "} {
		if !strings.Contains(it.Text, want) {
			t.Errorf("item lacks %q:\n%s", want, it.Text)
		}
	}
	feed, err := f.b.Feed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(feed.Items, func(x api.FeedItem) bool { return x.Kind == api.InboxCriteriaEdit })
	if i < 0 {
		t.Fatalf("feed = %+v, want the pending edit", feed.Items)
	}
	fi := feed.Items[i]
	var options []string
	for _, o := range fi.Options {
		options = append(options, o.ID)
	}
	if fi.Ticket != "DEV-30" || !strings.Contains(fi.Title, "DEV-30") || !strings.Contains(fi.Why, "the tracker said no") ||
		!slices.Equal(options, []string{"made", "retry"}) {
		t.Errorf("feed item = %+v, want DEV-30's, with why, to mark made or retry", fi)
	}
}

func TestMarkingACriteriaEditMadeClosesIt(t *testing.T) {
	t.Parallel()
	f, ed, it := pendingEditFixture(t)
	ctx := context.Background()
	fi := api.FeedItem{ID: api.FeedID(it), Kind: it.Kind}
	if _, err := f.b.TakeFeedOption(ctx, fi, "made", "", "ann"); err != nil {
		t.Fatal(err)
	}
	if left := criteriaItemsOf(t, f.b); len(left) != 0 || len(ed.writes)+len(ed.comments) != 0 {
		t.Errorf("left %+v, writes %q, comments %q; want it closed, the tracker untouched", left, ed.writes, ed.comments)
	}
	if _, err := f.b.MarkCriteriaEditMade(ctx, it.CriteriaEdit, "ann"); !errors.Is(err, api.ErrConflict) {
		t.Errorf("again = %v, want a conflict", err)
	}
	if _, err := f.b.RetryCriteriaEdit(ctx, 99, "ann"); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("unknown = %v, want not found", err)
	}
}

func TestRetryingACriteriaEditWritesItAndClosesIt(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		editor func(*fakeEditor) ticketEditor
	}{
		{"by its description", func(f *fakeEditor) ticketEditor { return f }},
		{"by its criteria write", func(f *fakeEditor) ticketEditor { return criteriaOnly{commentOnly{f}} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, ed, it := pendingEditFixture(t)
			f.b.cfg.Editor = func() (ticketEditor, error) { return tt.editor(ed), nil }
			fi := api.FeedItem{ID: api.FeedID(it), Kind: it.Kind}
			if _, err := f.b.TakeFeedOption(context.Background(), fi, "retry", "", "ann"); err != nil {
				t.Fatal(err)
			}
			got := tracker.CriteriaItems(ed.tickets["DEV-30"].Description)
			if want := []string{"The total is the sum of lines.", "Totals are rounded."}; !slices.Equal(got, want) {
				t.Errorf("criteria = %q, want %q", got, want)
			}
			if left := criteriaItemsOf(t, f.b); len(left) != 0 || len(ed.comments) != 0 {
				t.Errorf("left %+v, comments %q; want it closed with no comment", left, ed.comments)
			}
		})
	}
}

// A retry that fails leaves the change pending, saying why it failed now.
func TestARetryThatFailsKeepsTheCriteriaEdit(t *testing.T) {
	t.Parallel()
	f, ed, it := pendingEditFixture(t)
	ed.lose = true
	_, err := f.b.RetryCriteriaEdit(context.Background(), it.CriteriaEdit, "ann")
	if !errors.Is(err, api.ErrConflict) {
		t.Fatalf("retry = %v, want a conflict", err)
	}
	left := criteriaItemsOf(t, f.b)
	if len(left) != 1 || left[0].CriteriaEdit != it.CriteriaEdit || !strings.Contains(left[0].Reason, "reads back") {
		t.Errorf("left = %+v, want the same edit with the new reason", left)
	}
}

// fakeIssueGH puts on PATH a gh that keeps one issue, acme/api#30, reading as
// before until it is patched and as after from then on. Any other call fails.
func fakeIssueGH(t *testing.T, before, after string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"before": before, "after": after} {
		issue, err := json.Marshal(map[string]any{"number": 30, "state": "open", "body": body})
		if err != nil {
			t.Fatal(err)
		}
		reply := "HTTP/2.0 200 OK\r\nContent-Type: application/json\r\n\r\n" + string(issue)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(reply), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := `#!/bin/sh
cd "$(dirname "$0")" || exit 1
case "$*" in
*repos/acme/api/issues/30*) ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
case "$*" in
*PATCH*) cat >/dev/null; : >patched ;;
esac
if [ -f patched ]; then cat after; else cat before; fi
`
	//nolint:gosec // G306: the fake gh must be executable.
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A run started on a repository with no pack and no kept project keeps its
// tickets there, so a retry opens that repository's tracker.
func TestARetryOpensTheTrackerTheRunUsed(t *testing.T) {
	f := newBackendFixture(t)
	ctx := context.Background()
	fakeIssueGH(t, "## Acceptance criteria\n\n* Old.\n", "## Acceptance criteria\n\n* New.\n")
	// The server's own editor, as afm serve opens it, not the fixture's.
	f.b.cfg.Editor = nil
	f.b.cfg = withRealTrackers(f.b.cfg, f.st)
	options, err := json.Marshal(cli.RunOptions{GitHubRepo: "acme/api", Team: "DEV"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRunStart(ctx, f.run.ID, string(options)); err != nil {
		t.Fatal(err)
	}
	e, err := f.st.AddCriteriaEdit(ctx, store.CriteriaEdit{RunID: f.run.ID, Ticket: "DEV-30", Why: "GitHub was down",
		Add: []string{"New."}, Remove: []string{"Old."}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.RetryCriteriaEdit(ctx, e.ID, "ann"); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if left := criteriaItemsOf(t, f.b); len(left) != 0 {
		t.Errorf("left = %+v, want it closed", left)
	}
}

// criteriaOnly is a tracker that edits criteria but writes no description.
type criteriaOnly struct{ commentOnly }

func (c criteriaOnly) EditCriteria(ctx context.Context, key string, e tracker.CriteriaEdit) error {
	return tracker.EditDescriptionCriteria(ctx, c.f, key, e)
}
