package cli

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// changingFeed is a server whose feed is the first one for its first reads,
// then the second: something new needed the operator meanwhile.
type changingFeed struct {
	*apiBackend
	mu     sync.Mutex
	reads  int
	before int
	first  api.Feed
	second api.Feed
}

func (f *changingFeed) Feed(context.Context) (api.Feed, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.reads <= f.before {
		return f.first, nil
	}
	return f.second, nil
}

func (*changingFeed) TakeFeedOption(context.Context, api.FeedItem, string, string, string) (string, error) {
	return "", nil
}

var markLine = regexp.MustCompile(`Mark: ([0-9a-f]{16})`)

func markOf(t *testing.T, out string) string {
	t.Helper()
	m := markLine.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no mark in:\n%s", out)
	}
	return m[1]
}

var (
	quietFeed = api.Feed{Merging: []api.FeedMerge{{Server: "home", Ticket: "DEV-9", PR: 9, Waits: "ci", Why: "CI runs"}}}
	askFeed   = api.Feed{
		Items: []api.FeedItem{{ID: "decision:4", Server: "home", Kind: "decision", Title: "Which db?", Why: "afm asks",
			Options: []api.FeedOption{{ID: "1", Label: "Postgres", Recommended: true, Undo: true}}}},
		Merging: quietFeed.Merging,
	}
)

// afm inbox --wait with no mark prints the feed at once with its mark: with
// nothing to compare it to, the whole feed is the news.
func TestInboxWaitWithNoMarkPrintsNow(t *testing.T) {
	b := &changingFeed{apiBackend: &apiBackend{}, before: 100, first: quietFeed, second: askFeed}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"inbox", "--wait", "--every", "1ms"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "DEV-9  #9  ci: CI runs") {
		t.Fatalf("afm inbox --wait printed:\n%s\nwant the feed", out)
	}
	markOf(t, out)
}

// afm inbox --wait --since <mark> waits while the feed is the one marked,
// and prints the new feed and its new mark once it changes.
func TestInboxWaitSinceWaitsForAChange(t *testing.T) {
	b := &changingFeed{apiBackend: &apiBackend{}, before: 100, first: quietFeed}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"inbox", "--wait"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	mark := markOf(t, stdout.String())

	b = &changingFeed{apiBackend: &apiBackend{}, before: 3, first: quietFeed, second: askFeed}
	a, stdout, stderr = apiApp(t, b)
	if code := a.Run(context.Background(), []string{"inbox", "--wait", "--since", mark, "--every", "1ms"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	out := stdout.String()
	if b.reads != 4 {
		t.Fatalf("read the feed %d times, want 4: it returns at the first read that differs", b.reads)
	}
	if !strings.Contains(out, "decision  Which db?") || !strings.Contains(out, "options: 1 (Postgres, recommended)") {
		t.Fatalf("afm inbox --wait --since printed:\n%s\nwant the new decision", out)
	}
	if got := markOf(t, out); got == mark {
		t.Fatalf("mark %s did not change with the feed", got)
	}
}

// A mark that is already stale returns at once: the change happened while
// nothing was waiting, and is not missed.
func TestInboxWaitSinceStaleMarkReturnsAtOnce(t *testing.T) {
	b := &changingFeed{apiBackend: &apiBackend{}, before: 0, second: askFeed}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"inbox", "--wait", "--since", "0000000000000000", "--every", "1h"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if b.reads != 1 || !strings.Contains(stdout.String(), "Which db?") {
		t.Fatalf("reads %d, printed:\n%s\nwant one read and the feed", b.reads, stdout.String())
	}
}

// The mark is the same for the same feed read twice: it names what needs
// the operator, not when it was read.
func TestFeedMarkIsStable(t *testing.T) {
	again := askFeed
	again.Items = slices.Clone(askFeed.Items)
	if feedMark(askFeed) != feedMark(again) {
		t.Fatal("same feed, different marks")
	}
	if feedMark(askFeed) == feedMark(quietFeed) {
		t.Fatal("different feeds, same mark")
	}
	if feedMark(api.Feed{UndoSeconds: 10}) != feedMark(api.Feed{UndoSeconds: 20}) {
		t.Fatal("the undo window is not news, but it changed the mark")
	}
}

// --wait and --since read every server's feed, so they refuse a run, a
// mark without --wait, and a wait interval that is not positive.
func TestInboxWaitUsage(t *testing.T) {
	for _, args := range [][]string{
		{"inbox", "--wait", "--run", "3"},
		{"inbox", "--since", "abc"},
		{"inbox", "--wait", "--every", "0s"},
		{"inbox", "--wait", "extra"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			a, _, stderr := apiApp(t, &apiBackend{})
			if code := a.Run(context.Background(), args); code != exitUsage {
				t.Fatalf("exit %d, want %d; stderr %q", code, exitUsage, stderr.String())
			}
		})
	}
}
