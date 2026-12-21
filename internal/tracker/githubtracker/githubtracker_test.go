package githubtracker

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const criteria = "Why.\n\n## Acceptance criteria\n\n* It works\n"

func testConfig() Config {
	return Config{Repo: "o/r", Prefix: "AFM", Statuses: []string{"Todo", "In Progress", "In Review", "QA Failed"},
		Done: "Done", Closed: []string{"Won't Do"}}
}

func newTracker(t *testing.T, f *fakeGitHub) *Tracker {
	t.Helper()
	tr, err := New(f, testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return tr
}

func TestNewRefusesABadConfig(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*Config){
		"repo not owner/name":    func(c *Config) { c.Repo = "r" },
		"lower case prefix":      func(c *Config) { c.Prefix = "afm" },
		"prefix starting digit":  func(c *Config) { c.Prefix = "1A" },
		"no done status":         func(c *Config) { c.Done = "" },
		"a two line status":      func(c *Config) { c.Statuses = []string{"To\ndo"} },
		"a blank closed status":  func(c *Config) { c.Closed = []string{" "} },
		"a prefix with a hyphen": func(c *Config) { c.Prefix = "A-B" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := testConfig()
			change(&cfg)
			if _, err := New(newFake(), cfg); err == nil {
				t.Fatal("New accepted it")
			}
		})
	}
}

func TestKeysAreThePrefixAndTheIssueNumber(t *testing.T) {
	t.Parallel()
	tr := newTracker(t, newFake())
	cases := []struct {
		key  string
		want int
		ok   bool
	}{
		{"AFM-42", 42, true}, {"AFM-1", 1, true},
		{"XYZ-42", 0, false}, {"AFM-0", 0, false}, {"AFM-x", 0, false}, {"afm-4", 0, false},
		{"AFM-", 0, false}, {"AFM-42-1", 0, false}, {"AFM-12345678901", 0, false},
	}
	for _, tc := range cases {
		n, err := tr.Number(tc.key)
		if tc.ok != (err == nil) || n != tc.want {
			t.Errorf("Number(%q) = %d, %v; want %d, ok %v", tc.key, n, err, tc.want, tc.ok)
		}
		if !tc.ok && !errors.Is(err, tracker.ErrNotFound) {
			t.Errorf("Number(%q) error %v does not wrap ErrNotFound", tc.key, err)
		}
	}
	if got := tr.Key(42); got != "AFM-42" {
		t.Errorf("Key(42) = %q", got)
	}
}

func TestGetReadsTheIssue(t *testing.T) {
	t.Parallel()
	f := newFake()
	f.milestones = []milestone{{Number: 1, Title: "Payments"}}
	parent := f.add(fakeIssue{title: "Epic"})
	cases := []struct {
		name string
		is   fakeIssue
		want tracker.Ticket
	}{
		{"open with a status, priority and milestone",
			fakeIssue{title: "A", body: "x\r\ny", labels: []string{"bug", "status: In Progress", "priority: high"}, milestone: 1,
				assignees: []string{"ann", "bob"}, parent: parent},
			tracker.Ticket{Title: "A", Description: "x\ny", Status: "In Progress", Priority: 2, Project: "Payments",
				Assignee: "ann", Parent: "AFM-1", Labels: []string{"bug", "status: In Progress", "priority: high"}}},
		{"open with no status", fakeIssue{title: "B"}, tracker.Ticket{Title: "B", Unassigned: true, Labels: []string{}}},
		{"closed as completed", fakeIssue{title: "C", state: "closed", reason: "completed", labels: []string{"status: In Review"}},
			tracker.Ticket{Title: "C", Status: "Done", Unassigned: true, Labels: []string{"status: In Review"}}},
		{"closed with no reason", fakeIssue{title: "D", state: "closed"},
			tracker.Ticket{Title: "D", Status: "Done", Unassigned: true, Labels: []string{}}},
		{"closed as not planned", fakeIssue{title: "E", state: "closed", reason: "not_planned"},
			tracker.Ticket{Title: "E", Status: "Won't Do", Unassigned: true, Labels: []string{}}},
		{"the most urgent priority wins", fakeIssue{title: "F", labels: []string{"Priority: Low", "priority: urgent"}},
			tracker.Ticket{Title: "F", Priority: 1, Unassigned: true, Labels: []string{"Priority: Low", "priority: urgent"}}},
	}
	tr := newTracker(t, f)
	for _, tc := range cases {
		n := f.add(tc.is)
		got, err := tr.Get(context.Background(), tr.Key(n))
		if err != nil {
			t.Fatalf("%s: Get: %v", tc.name, err)
		}
		want := tc.want
		want.Key, want.ID, want.URL = tr.Key(n), got.ID, "https://github.com/o/r/issues/"+got.Key[4:]
		if got.ID == "" || !equalTicket(got, want) {
			t.Errorf("%s: Get =\n%+v\nwant\n%+v", tc.name, got, want)
		}
	}
}

func equalTicket(a, b tracker.Ticket) bool {
	la, lb := a.Labels, b.Labels
	a.Labels, b.Labels = nil, nil
	return reflect.DeepEqual(a, b) && slices.Equal(la, lb)
}

func TestNotFound(t *testing.T) {
	t.Parallel()
	f := newFake()
	pr := f.add(fakeIssue{title: "a PR", pr: true})
	tr := newTracker(t, f)
	ctx := context.Background()
	for _, key := range []string{"AFM-99", tr.Key(pr), "XYZ-1", "AFM-x"} {
		calls := map[string]error{}
		_, calls["Get"] = tr.Get(ctx, key)
		calls["Comment"] = tr.Comment(ctx, key, "hi")
		_, calls["Comments"] = tr.Comments(ctx, key)
		calls["MoveTo"] = tr.MoveTo(ctx, key, "Done")
		calls["SetDescription"] = tr.SetDescription(ctx, key, "x")
		calls["EditCriteria"] = tr.EditCriteria(ctx, key, tracker.CriteriaEdit{Add: []string{"x"}})
		calls["Link"] = tr.Link(ctx, key, "AFM-98", tracker.LinkBlocks)
		calls["Unlink"] = tr.Unlink(ctx, key, "AFM-98", tracker.LinkBlocks)
		_, calls["Create under it"] = tr.Create(ctx, tracker.NewTicket{Title: "T", Parent: key})
		for name, err := range calls {
			if !errors.Is(err, tracker.ErrNotFound) {
				t.Errorf("%s(%s) = %v, want ErrNotFound", name, key, err)
			}
		}
	}
	if f.count("POST") != 0 || f.count("PATCH") != 0 {
		t.Errorf("a missing ticket was written to: %v", f.calls)
	}
}

func TestStatusesAreThePacksInOrder(t *testing.T) {
	t.Parallel()
	tr := newTracker(t, newFake())
	got, err := tr.Statuses(context.Background(), "AFM")
	want := []string{"Todo", "In Progress", "In Review", "QA Failed", "Done", "Won't Do"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("Statuses = %v, %v; want %v", got, err, want)
	}
	if _, err := tr.Statuses(context.Background(), "OTHER"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("Statuses of another team = %v, want ErrNotFound", err)
	}
	if got, err := tr.Statuses(context.Background(), ""); err != nil || len(got) != len(want) {
		t.Errorf("Statuses with no team = %v, %v", got, err)
	}
}

func TestAFailingCallIsWrapped(t *testing.T) {
	t.Parallel()
	f := newFake()
	n := f.add(fakeIssue{title: "A", labels: []string{"status: Todo"}, body: criteria})
	boom := errors.New("boom")
	f.fail["GET issues/n"] = boom
	tr := newTracker(t, f)
	if _, err := tr.Get(context.Background(), tr.Key(n)); !errors.Is(err, boom) || errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("Get = %v, want boom and not not-found", err)
	}
	if _, err := tr.ListReady(context.Background(), tracker.Query{Keys: []string{tr.Key(n)}, State: "Todo"}); !errors.Is(err, boom) {
		t.Errorf("keyed ListReady = %v, want boom", err)
	}
	f.fail["GET issues"] = boom
	if _, err := tr.ListReady(context.Background(), tracker.Query{State: "Todo"}); !errors.Is(err, boom) {
		t.Errorf("ListReady = %v, want boom", err)
	}
}
