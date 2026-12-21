package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// feedAPIBackend has a feed, as afm serve has.
type feedAPIBackend struct {
	*apiBackend
	feed api.Feed
}

func (f feedAPIBackend) Feed(context.Context) (api.Feed, error) { return f.feed, nil }

func (feedAPIBackend) TakeFeedOption(context.Context, api.FeedItem, string, string, string) (string, error) {
	return "", nil
}

// afm inbox with no run prints the feed in its order, each item with why,
// what it unblocks and its options; then what is merging.
func TestInboxPrintsTheFeed(t *testing.T) {
	since := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)
	b := feedAPIBackend{apiBackend: &apiBackend{}, feed: api.Feed{
		Items: []api.FeedItem{
			{ID: "plan:2", Kind: "plan", Title: "Approve run 2's plan", Why: "the run starts once approved", Unblocks: 1, Since: &since,
				Details: "Approve run 2's plan\nwith 1 ticket", Options: []api.FeedOption{{ID: "approve", Label: "Approve", Recommended: true, Undo: true}}},
			{ID: "decision:1", Kind: "decision", Title: "Which db?", Why: "afm asks", Unblocks: 3,
				Options: []api.FeedOption{{ID: "1", Label: "Postgres", Undo: true}}},
			{ID: "merge:1:DEV-1", Kind: "merge", Title: "Merge DEV-1", Why: "ready", Options: []api.FeedOption{{ID: "merge", Label: "Merge"}}},
		},
		Merging: []api.FeedMerge{{Ticket: "DEV-9", PR: 9, Waits: "ci", Why: "CI runs"}},
	}}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"inbox"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	out := stdout.String()
	// The server orders it: most unblocking first.
	order := []string{"decision  Which db?", "plan  Approve run 2's plan", "why: the run starts once approved; unblocks 1; since Dec 1 09:00",
		"with 1 ticket", "options: approve (Approve, recommended)", "merge  Merge DEV-1", "options: merge (Merge, cannot be undone)",
		"Merging", "DEV-9  #9  ci: CI runs"}
	at := 0
	for _, w := range order {
		i := strings.Index(out[at:], w)
		if i < 0 {
			t.Fatalf("afm inbox printed:\n%s\nwant %q after position %d", out, w, at)
		}
		at += i + len(w)
	}
}

// afm inbox says how to answer a question or message from the command line,
// naming the item's server when the feed joins several.
func TestInboxSaysHowToReplyFromTheCommandLine(t *testing.T) {
	b := feedAPIBackend{apiBackend: &apiBackend{}, feed: api.Feed{
		Items: []api.FeedItem{
			{ID: "question:39", Kind: "question", Title: "where is the feature map?", Why: "builder-DEV-383 asks you", Run: 30, Server: "globex",
				Options: []api.FeedOption{{ID: "reply", Label: "Reply", Text: api.TextRequired, Undo: true}}},
			{ID: "message:41", Kind: "message", Title: "fyi", Why: "architect wrote to you", Run: 30,
				Options: []api.FeedOption{{ID: "reply", Label: "Reply", Text: api.TextRequired, Undo: true}}},
		},
	}}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"inbox"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	out := stdout.String()
	for _, w := range []string{`reply: afm reply --server globex --run 30 39 "<text>"`, `reply: afm reply --run 30 41 "<text>"`} {
		if !strings.Contains(out, w) {
			t.Errorf("afm inbox printed:\n%s\nwant %q", out, w)
		}
	}
}
