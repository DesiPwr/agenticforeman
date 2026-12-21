package githubtracker

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func TestCreateMakesTheIssueAsAsked(t *testing.T) {
	t.Parallel()
	f := newFake()
	epic := f.add(fakeIssue{title: "Epic"})
	tr := newTracker(t, f)
	ctx := context.Background()
	nt := tracker.NewTicket{Team: "AFM", Project: "Payments", Status: "Todo", Title: "Refunds", Description: criteria,
		Priority: 2, Labels: []string{"backend"}, Parent: tr.Key(epic)}
	got, err := tr.Create(ctx, nt)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := []string{"backend", "status: Todo", "priority: high"}
	if got.Title != "Refunds" || got.Status != "Todo" || got.Project != "Payments" || got.Parent != tr.Key(epic) ||
		got.Priority != 2 || !slices.Equal(got.Labels, want) || got.Description != criteria {
		t.Errorf("Create = %+v", got)
	}
	if len(f.milestones) != 1 || f.milestones[0].Title != "Payments" {
		t.Errorf("milestones = %+v, want Payments made", f.milestones)
	}
	// The milestone and labels are there now, so a second ticket makes none.
	if _, err := tr.Create(ctx, tracker.NewTicket{Project: "Payments", Status: "Todo", Title: "Two", Labels: []string{"backend"}}); err != nil {
		t.Fatalf("second Create: %v", err)
	}
	if len(f.milestones) != 1 || f.count("POST repos/o/r/labels") != 3 {
		t.Errorf("second create made more: milestones %v, calls %v", f.milestones, f.calls)
	}
}

func TestCreateInADoneStatusClosesIt(t *testing.T) {
	t.Parallel()
	f := newFake()
	tr := newTracker(t, f)
	got, err := tr.Create(context.Background(), tracker.NewTicket{Title: "Old", Status: "Done"})
	if err != nil || got.Status != "Done" {
		t.Fatalf("Create = %+v, %v", got, err)
	}
	if is := f.issue(1); is.state != "closed" || is.reason != "completed" {
		t.Errorf("issue %s (%s), want closed as completed", is.state, is.reason)
	}
}

func TestCreateRefuses(t *testing.T) {
	t.Parallel()
	f := newFake()
	tr := newTracker(t, f)
	ctx := context.Background()
	for name, nt := range map[string]tracker.NewTicket{
		"another team":     {Team: "XYZ", Title: "T"},
		"a blank title":    {Title: " "},
		"a two line title": {Title: "a\nb"},
		"a missing parent": {Title: "T", Parent: "AFM-9"},
		"a two line state": {Title: "T", Status: "a\nb"},
	} {
		if _, err := tr.Create(ctx, nt); err == nil {
			t.Errorf("%s: Create succeeded", name)
		}
	}
	if f.count("POST repos/o/r/issues") != 0 {
		t.Errorf("an issue was made: %v", f.calls)
	}
}

// Once the issue exists, every failure keeps its key and wraps
// ErrReadBack, so a question is never filed twice.
func TestACreateThatGoesWrongAfterTheIssueExistsKeepsItsKey(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	cases := []struct {
		name string
		set  func(f *fakeGitHub)
	}{
		{"the parent is not set", func(f *fakeGitHub) { f.drop["POST issues/sub_issues"] = true }},
		{"setting the parent fails", func(f *fakeGitHub) { f.fail["POST issues/sub_issues"] = boom }},
		{"the issue is not there to read", func(f *fakeGitHub) { f.drop["POST issues"] = true }},
		{"closing it does not land", func(f *fakeGitHub) { f.drop["PATCH issues/n"] = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFake()
			epic := f.add(fakeIssue{title: "Epic"})
			tc.set(f)
			tr := newTracker(t, f)
			got, err := tr.Create(context.Background(), tracker.NewTicket{Title: "T", Parent: tr.Key(epic), Status: "Done"})
			if !errors.Is(err, tracker.ErrReadBack) || got.Key != "AFM-2" {
				t.Fatalf("Create = %+v, %v; want key AFM-2 and ErrReadBack", got, err)
			}
		})
	}
}

func TestCreateFailsWhenGitHubDoes(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for _, route := range []string{"POST issues", "GET labels", "POST labels", "GET milestones", "POST milestones"} {
		f := newFake()
		f.fail[route] = boom
		tr := newTracker(t, f)
		got, err := tr.Create(context.Background(), tracker.NewTicket{Title: "T", Project: "P", Labels: []string{"x"}})
		if !errors.Is(err, boom) || got.Key != "" {
			t.Errorf("%s failing: Create = %+v, %v; want boom and no key", route, got, err)
		}
	}
	f := newFake()
	f.drop["POST milestones"] = true
	tr := newTracker(t, f)
	if _, err := tr.Create(context.Background(), tracker.NewTicket{Title: "T", Project: "P"}); !errors.Is(err, tracker.ErrReadBack) {
		t.Errorf("a milestone that is not made = %v, want ErrReadBack", err)
	}
}

func TestReadBackMismatches(t *testing.T) {
	t.Parallel()
	nt := tracker.NewTicket{Title: "T", Status: "Todo", Project: "P", Parent: "AFM-1", Priority: 1, Description: criteria, Labels: []string{"x"}}
	good := tracker.Ticket{Title: "T", Status: "Todo", Project: "P", Parent: "AFM-1", Priority: 1, Description: criteria, Labels: []string{"x"}}
	cases := map[string]func(*tracker.Ticket){
		"title":    func(t *tracker.Ticket) { t.Title = "U" },
		"status":   func(t *tracker.Ticket) { t.Status = "Done" },
		"project":  func(t *tracker.Ticket) { t.Project = "" },
		"parent":   func(t *tracker.Ticket) { t.Parent = "" },
		"priority": func(t *tracker.Ticket) { t.Priority = 0 },
		"criteria": func(t *tracker.Ticket) { t.Description = "none" },
		"labels":   func(t *tracker.Ticket) { t.Labels = nil },
	}
	if err := sameAsAsked(good, nt); err != nil {
		t.Fatalf("sameAsAsked(good) = %v", err)
	}
	for name, change := range cases {
		got := good
		change(&got)
		if err := sameAsAsked(got, nt); !errors.Is(err, tracker.ErrReadBack) {
			t.Errorf("%s differs: %v, want ErrReadBack", name, err)
		}
	}
}

func question(blocks, parent string) tracker.Question {
	return tracker.Question{Summary: "Q: which window?", Context: "It says nothing.", Options: []string{"30 days", "60 days"},
		Source: "https://example.com/r", Blocks: blocks, Parent: parent, Marker: "afm-decision-8"}
}

func TestFileQuestionAssignsTheOwner(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		parent *fakeIssue
		want   string
	}{
		{"the parent's assignee", &fakeIssue{title: "Epic", assignees: []string{"ann"}, author: login{Login: "bob", Type: "User"}}, "ann"},
		{"the parent's author", &fakeIssue{title: "Epic", author: login{Login: "bob", Type: "User"}}, "bob"},
		{"the operator, when a bot wrote the parent", &fakeIssue{title: "Epic", author: login{Login: "bot[bot]", Type: "Bot"}}, "operator"},
		{"the operator, with no parent", nil, "operator"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFake()
			story := f.add(fakeIssue{title: "Story", body: criteria, labels: []string{"status: Todo"}})
			tr := newTracker(t, f)
			parent := ""
			if tc.parent != nil {
				parent = tr.Key(f.add(*tc.parent))
			}
			got, err := tr.FileQuestion(context.Background(), question(tr.Key(story), parent))
			if err != nil {
				t.Fatalf("FileQuestion: %v", err)
			}
			if got.Assignee != tc.want || got.Parent != parent || !slices.Contains(got.Labels, tracker.LabelQuestion) {
				t.Errorf("question = %+v; want assigned to %s under %q with the question label", got, tc.want, parent)
			}
			set, _ := tr.ListReady(context.Background(), tracker.Query{State: "Todo"})
			if len(set.Blocked) != 1 || !slices.Equal(set.Blocked[0].By, []string{got.Key}) {
				t.Errorf("the story is not blocked by the question: %+v", set)
			}
		})
	}
}

func TestFileQuestionKeepsTheTicketWhenAssigningFails(t *testing.T) {
	t.Parallel()
	f := newFake()
	story := f.add(fakeIssue{title: "Story"})
	f.unassignable["operator"] = true
	tr := newTracker(t, f)
	got, err := tr.FileQuestion(context.Background(), question(tr.Key(story), ""))
	if got.Key == "" || !errors.Is(err, tracker.ErrReadBack) {
		t.Fatalf("FileQuestion = %+v, %v; want the ticket and ErrReadBack", got, err)
	}
	f2 := newFake()
	f2.add(fakeIssue{title: "Story"})
	f2.fail["GET user"] = errors.New("gh is logged out")
	tr2 := newTracker(t, f2)
	if got, err := tr2.FileQuestion(context.Background(), question("AFM-1", "")); got.Key == "" || err == nil {
		t.Fatalf("FileQuestion with no login = %+v, %v; want the ticket and an error", got, err)
	}
	if _, err := tr2.FileQuestion(context.Background(), tracker.Question{Summary: "no"}); err == nil {
		t.Error("a malformed question was filed")
	}
}

func TestFileQuestionThatOnlyRelates(t *testing.T) {
	t.Parallel()
	f := newFake()
	story := f.add(fakeIssue{title: "Story"})
	tr := newTracker(t, f)
	q := question(tr.Key(story), "")
	q.Link = tracker.LinkRelates
	got, err := tr.FileQuestion(context.Background(), q)
	if err != nil {
		t.Fatalf("FileQuestion: %v", err)
	}
	if len(f.issue(story).blockedBy) != 0 {
		t.Error("a related question blocks the story")
	}
	cs, _ := tr.Comments(context.Background(), got.Key)
	if len(cs) != 1 || cs[0].Body != relatedBody(story) {
		t.Errorf("question comments = %+v", cs)
	}
}

func TestFindQuestion(t *testing.T) {
	t.Parallel()
	f := newFake()
	f.milestones = []milestone{{Number: 1, Title: "Pay"}}
	marker := "\n\n" + tracker.MarkerLine("afm-decision-8")
	f.add(fakeIssue{title: "closed", body: marker, labels: []string{"question"}, state: "closed"})
	f.add(fakeIssue{title: "unlabelled", body: marker})
	f.add(fakeIssue{title: "other marker", body: tracker.MarkerLine("afm-decision-80"), labels: []string{"question"}})
	first := f.add(fakeIssue{title: "first", body: "x" + marker, labels: []string{"question"}, milestone: 1})
	f.add(fakeIssue{title: "second", body: marker, labels: []string{"question"}, milestone: 1})
	tr := newTracker(t, f)
	ctx := context.Background()
	got, err := tr.FindQuestion(ctx, tracker.Query{Team: "AFM", Project: "Pay"}, "afm-decision-8")
	if err != nil || got.Key != tr.Key(first) {
		t.Fatalf("FindQuestion = %+v, %v; want %s", got, err, tr.Key(first))
	}
	for name, q := range map[string]tracker.Query{"no milestone": {Project: "None"}, "another team": {Team: "X"}} {
		if _, err := tr.FindQuestion(ctx, q, "afm-decision-8"); !errors.Is(err, tracker.ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", name, err)
		}
	}
	if _, err := tr.FindQuestion(ctx, tracker.Query{}, "afm-decision-9"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("an unknown marker: %v, want ErrNotFound", err)
	}
}
