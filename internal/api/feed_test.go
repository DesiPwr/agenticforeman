package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/setup"
)

// feedBackend answers the feed from its items and records each option it
// takes, as "<item> <option> <text> <by>".
type feedBackend struct {
	*fakeBackend
	mu    sync.Mutex
	feed  Feed
	took  []string
	fails error
}

func (f *feedBackend) Feed(context.Context) (Feed, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.feed
	out.Items = slices.Clone(f.feed.Items)
	return out, nil
}

func (f *feedBackend) TakeFeedOption(_ context.Context, it FeedItem, option, text, by string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fails != nil {
		return "", f.fails
	}
	f.took = append(f.took, strings.Join([]string{it.ID, option, text, by}, " "))
	// Taking an item resolves it: it leaves the feed.
	f.feed.Items = slices.DeleteFunc(f.feed.Items, func(x FeedItem) bool { return x.ID == it.ID })
	return "did " + option, nil
}

func (f *feedBackend) taken() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.took)
}

// Inbox is the feed's items as inbox items, so the inbox's filtering of
// pending actions shows.
func (f *feedBackend) Inbox(_ context.Context, _ RunRef) ([]InboxItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []InboxItem
	for _, it := range f.feed.Items {
		run, _ := strings.CutPrefix(it.ID, "plan:")
		if run != it.ID {
			out = append(out, InboxItem{Kind: "plan", RunID: atoi(run)})
		}
	}
	return out, nil
}

func atoi(s string) int64 {
	var n int64
	for _, c := range s {
		n = n*10 + int64(c-'0')
	}
	return n
}

func at(h int) *time.Time {
	t := time.Date(2026, 12, 1, h, 0, 0, 0, time.UTC)
	return &t
}

var (
	undoable = []FeedOption{{ID: "approve", Label: "Approve", Recommended: true, Undo: true},
		{ID: "reject", Label: "Reject", Text: TextRequired, Undo: true}}
	atOnce = []FeedOption{{ID: "merge", Label: "Merge"}}
)

func newFeedServer(t *testing.T, b Backend, cfg ServerConfig) *Client {
	t.Helper()
	cfg.Token, cfg.Poll = testToken, 5*time.Millisecond
	s, err := NewServer(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	c, err := NewClient(ts.URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func ids(items []FeedItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Server + "/" + it.ID
	}
	return out
}

// The feed holds this server's items and every peer's, each saying its
// server, most unblocking first, then oldest; a peer that does not answer
// is an item of its own and hides no other.
func TestFeedJoinsServersInOrder(t *testing.T) {
	t.Parallel()
	peer := &feedBackend{fakeBackend: &fakeBackend{}, feed: Feed{
		Items:   []FeedItem{{ID: "held:3:T-9", Kind: "held", Unblocks: 3, Since: at(9)}, {ID: "plan:4", Kind: "plan", Unblocks: 1, Since: at(1)}},
		Merging: []FeedMerge{{Ticket: "T-8", Waits: "ci"}},
	}}
	peerClient := newFeedServer(t, peer, ServerConfig{Server: "team"})
	gone, err := NewClient("http://127.0.0.1:1", testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	own := &feedBackend{fakeBackend: &fakeBackend{}, feed: Feed{
		Items: []FeedItem{
			{ID: "decision:1", Kind: "decision", Unblocks: 3, Since: at(5)},
			{ID: "github_limit", Kind: "github_limit"},
			{ID: "plan:2", Kind: "plan", Unblocks: 1, Since: at(1)},
			{ID: "merge:1:T-1", Kind: "merge", Unblocks: 1, Since: at(3)},
		},
		Resolved: []FeedNote{{Kind: "tracker_limit", Text: "afm waits"}},
	}}
	c := newFeedServer(t, own, ServerConfig{Server: "own", Peers: func(context.Context) []FeedPeer {
		return []FeedPeer{{Name: "team", Client: peerClient}, {Name: "gone", Client: gone}, {Name: "notoken", Err: errors.New("no token file")}}
	}})
	f, err := c.Feed(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"own/decision:1", "team/held:3:T-9", "own/plan:2", "team/plan:4", "own/merge:1:T-1", "gone/connection:gone", "notoken/connection:notoken", "own/github_limit"}
	if got := ids(f.Items); !slices.Equal(got, want) {
		t.Fatalf("feed = %v, want %v", got, want)
	}
	if len(f.Merging) != 1 || f.Merging[0].Server != "team" || len(f.Resolved) != 1 || f.Resolved[0].Server != "own" {
		t.Errorf("merging = %+v, resolved = %+v; want each with its server", f.Merging, f.Resolved)
	}
	if f.UndoSeconds != 10 {
		t.Errorf("undo_seconds = %d, want the default 10", f.UndoSeconds)
	}
	local, err := c.Feed(t.Context(), true)
	if err != nil || len(local.Items) != 4 {
		t.Errorf("local feed = %v, %v; want this server's 4 items alone", ids(local.Items), err)
	}
}

// A setup check that fails is an item; the check runs once in the
// background and the feed waits for it only briefly.
func TestFeedRaisesFailingSetupChecks(t *testing.T) {
	t.Parallel()
	var runs int
	var mu sync.Mutex
	b := &feedBackend{fakeBackend: &fakeBackend{}}
	c := newFeedServer(t, b, ServerConfig{Setup: func(context.Context, func(setup.Report)) (setup.Report, error) {
		mu.Lock()
		runs++
		mu.Unlock()
		return setup.Report{Items: []setup.Item{{Name: "GitHub login", State: setup.Missing, Fix: "gh auth login"}, {Name: "git", State: setup.Done}}}, nil
	}})
	for range 2 {
		f, err := c.Feed(t.Context(), true)
		if err != nil {
			t.Fatal(err)
		}
		if len(f.Items) != 1 || f.Items[0].ID != "setup:GitHub login" || f.Items[0].Details != "gh auth login" {
			t.Fatalf("feed = %+v, want the failing setup check", f.Items)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if runs != 1 {
		t.Errorf("setup ran %d times, want once for two reads", runs)
	}
}

// An undoable option waits out its window: the item leaves the feed and
// the inbox meanwhile, and undoing it puts it back with nothing taken.
func TestFeedUndoInsideTheWindowRestoresTheItem(t *testing.T) {
	t.Parallel()
	b := &feedBackend{fakeBackend: &fakeBackend{}, feed: Feed{Items: []FeedItem{{ID: "plan:2", Kind: "plan", Options: undoable}}}}
	c := newFeedServer(t, b, ServerConfig{UndoWindow: time.Hour})
	a, err := c.FeedAct(t.Context(), FeedActRequest{Item: "plan:2", Option: "approve", By: "n"})
	if err != nil {
		t.Fatal(err)
	}
	if a.State != ActionPending || a.UndoUntil == nil || a.ID == "" {
		t.Fatalf("action = %+v, want pending with its window", a)
	}
	f, err := c.Feed(t.Context(), true)
	if err != nil || len(f.Items) != 0 {
		t.Fatalf("feed while pending = %v, %v; want the item gone", ids(f.Items), err)
	}
	if in, err := c.Inbox(t.Context(), Latest); err != nil || len(in) != 0 {
		t.Fatalf("inbox while pending = %+v, %v; want it gone there too", in, err)
	}
	u, err := c.FeedUndo(t.Context(), "", a.ID)
	if err != nil || u.State != ActionUndone {
		t.Fatalf("undo = %+v, %v; want undone", u, err)
	}
	f, err = c.Feed(t.Context(), true)
	if err != nil || len(f.Items) != 1 {
		t.Fatalf("feed after undo = %v, %v; want the item back", ids(f.Items), err)
	}
	if got := b.taken(); len(got) != 0 {
		t.Errorf("taken = %v, want nothing", got)
	}
	if _, err := c.FeedUndo(t.Context(), "", a.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("second undo = %v, want a conflict", err)
	}
}

// Once the window passes the option is taken as its own call takes it,
// and undo is refused.
func TestFeedUndoAfterTheWindowIsRefused(t *testing.T) {
	t.Parallel()
	b := &feedBackend{fakeBackend: &fakeBackend{}, feed: Feed{Items: []FeedItem{{ID: "plan:2", Kind: "plan", Options: undoable}}}}
	c := newFeedServer(t, b, ServerConfig{UndoWindow: 20 * time.Millisecond})
	a, err := c.FeedAct(t.Context(), FeedActRequest{Item: "plan:2", Option: "reject", Text: "wrong epic", By: "n"})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); len(b.taken()) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the action was never taken")
		}
	}
	if got := b.taken(); !slices.Equal(got, []string{"plan:2 reject wrong epic n"}) {
		t.Errorf("taken = %v", got)
	}
	if _, err := c.FeedUndo(t.Context(), "", a.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("undo after the window = %v, want a conflict", err)
	}
}

// An option that cannot be undone is taken at once, and says done.
func TestFeedActTakesAnOptionThatCannotBeUndoneAtOnce(t *testing.T) {
	t.Parallel()
	b := &feedBackend{fakeBackend: &fakeBackend{}, feed: Feed{Items: []FeedItem{{ID: "merge:1:T-1", Kind: "merge", Options: atOnce}}}}
	c := newFeedServer(t, b, ServerConfig{UndoWindow: time.Hour})
	a, err := c.FeedAct(t.Context(), FeedActRequest{Item: "merge:1:T-1", Option: "merge", By: "n"})
	if err != nil || a.State != ActionDone || a.Result != "did merge" {
		t.Fatalf("act = %+v, %v; want done at once", a, err)
	}
	if _, err := c.FeedUndo(t.Context(), "", a.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("undo = %v, want a conflict", err)
	}
	b.fails = ErrConflict
	b.feed.Items = []FeedItem{{ID: "merge:1:T-1", Kind: "merge", Options: atOnce}}
	if _, err := c.FeedAct(t.Context(), FeedActRequest{Item: "merge:1:T-1", Option: "merge"}); !errors.Is(err, ErrConflict) {
		t.Errorf("a refused merge = %v, want its own conflict", err)
	}
}

func TestFeedActRefusesWhatTheItemDoesNotTake(t *testing.T) {
	t.Parallel()
	b := &feedBackend{fakeBackend: &fakeBackend{}, feed: Feed{Items: []FeedItem{{ID: "plan:2", Kind: "plan", Options: undoable}}}}
	c := newFeedServer(t, b, ServerConfig{})
	for _, tc := range []struct {
		name string
		req  FeedActRequest
		want error
	}{
		{"unknown option", FeedActRequest{Item: "plan:2", Option: "merge"}, ErrInvalid},
		{"text required", FeedActRequest{Item: "plan:2", Option: "reject"}, ErrInvalid},
		{"text not taken", FeedActRequest{Item: "plan:2", Option: "approve", Text: "x"}, ErrInvalid},
		{"gone item", FeedActRequest{Item: "plan:9", Option: "approve"}, ErrNotFound},
		{"unknown server", FeedActRequest{Server: "elsewhere", Item: "plan:2", Option: "approve"}, ErrNotFound},
	} {
		if _, err := c.FeedAct(t.Context(), tc.req); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
}

// An item of another server is acted on there, and undone there.
func TestFeedActReachesThePeerThatHoldsTheItem(t *testing.T) {
	t.Parallel()
	peer := &feedBackend{fakeBackend: &fakeBackend{}, feed: Feed{Items: []FeedItem{{ID: "plan:4", Kind: "plan", Options: undoable}}}}
	peerClient := newFeedServer(t, peer, ServerConfig{Server: "team", UndoWindow: time.Hour})
	gone, err := NewClient("http://127.0.0.1:1", testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	own := &feedBackend{fakeBackend: &fakeBackend{}}
	c := newFeedServer(t, own, ServerConfig{Server: "own", Peers: func(context.Context) []FeedPeer {
		return []FeedPeer{{Name: "team", Client: peerClient}, {Name: "gone", Client: gone}}
	}})
	a, err := c.FeedAct(t.Context(), FeedActRequest{Server: "team", Item: "plan:4", Option: "approve"})
	if err != nil || a.State != ActionPending || a.Server != "team" {
		t.Fatalf("act = %+v, %v; want pending on team", a, err)
	}
	if f, err := c.Feed(t.Context(), false); err != nil || slices.Contains(ids(f.Items), "team/plan:4") {
		t.Fatalf("feed = %v, %v; want team's pending item gone", ids(f.Items), err)
	}
	if u, err := c.FeedUndo(t.Context(), "team", a.ID); err != nil || u.State != ActionUndone {
		t.Fatalf("undo = %+v, %v", u, err)
	}
	if _, err := c.FeedAct(t.Context(), FeedActRequest{Server: "gone", Item: "plan:4", Option: "approve"}); err == nil ||
		!strings.Contains(err.Error(), "502") && !strings.Contains(err.Error(), "does not answer") {
		t.Errorf("act on a server that does not answer = %v, want it said", err)
	}
}

func TestFeedIsNotFoundWithoutAFeedBackend(t *testing.T) {
	t.Parallel()
	c := newFeedServer(t, &fakeBackend{}, ServerConfig{})
	if _, err := c.Feed(t.Context(), false); !errors.Is(err, ErrNotFound) {
		t.Errorf("Feed = %v, want not found", err)
	}
	if _, err := c.FeedAct(t.Context(), FeedActRequest{Item: "x", Option: "y"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("FeedAct = %v, want not found", err)
	}
}

func TestFeedIDNamesEachInboxItem(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		it   InboxItem
		want string
	}{
		{InboxItem{Kind: "decision", Decision: 12, RunID: 3}, "decision:12"},
		{InboxItem{Kind: InboxAnswerNotApplied, Decision: 12}, "answer_not_applied:12"},
		{InboxItem{Kind: "plan", RunID: 9}, "plan:9"},
		{InboxItem{Kind: "held", RunID: 7, Ticket: "DEV-4"}, "held:7:DEV-4"},
		{InboxItem{Kind: "question", RunID: 7, Message: 5}, "question:5"},
		{InboxItem{Kind: "tracker", RunID: 7}, "tracker:7"},
		{InboxItem{Kind: InboxBaseRed, Subject: "o/r"}, "base_red:o/r"},
		{InboxItem{Kind: InboxGitHubLimit}, "github_limit"},
		{InboxItem{Kind: InboxUnplaced, Ticket: "DEV-9"}, "unplaced:DEV-9"},
		{InboxItem{Kind: InboxUsageLimit, RunID: 4}, "usage_limit:4"},
	} {
		if got := FeedID(tc.it); got != tc.want {
			t.Errorf("FeedID(%+v) = %q, want %q", tc.it, got, tc.want)
		}
	}
	a := FeedID(InboxItem{Kind: InboxDisk, RunID: 1, Text: "disk is 95% full"})
	b := FeedID(InboxItem{Kind: InboxDisk, RunID: 1, Text: "sandboxes take 40 GB"})
	if a == b || !strings.HasPrefix(a, "disk:1:") {
		t.Errorf("disk ids %q and %q: want each line its own id", a, b)
	}
}

// statusError maps a refused value to ErrInvalid, so a peer's refusal
// keeps its meaning when it is passed on.
func TestStatusErrorKeepsABadRequest(t *testing.T) {
	t.Parallel()
	if err := (&statusError{code: http.StatusBadRequest}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a 400 is not ErrInvalid")
	}
}
