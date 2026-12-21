package githubtracker

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func keys(ts []tracker.Ticket) []string {
	out := []string{}
	for _, t := range ts {
		out = append(out, t.Key)
	}
	return out
}

// More ready issues than one page, with pull requests among them, are all
// listed, pull requests left out, in priority then number order.
func TestListReadyReadsEveryPageAndLeavesOutPullRequests(t *testing.T) {
	t.Parallel()
	f := newFake()
	var want []string
	urgent := 0
	for i := range 130 {
		pr := i%10 == 0
		labels := []string{"status: Todo"}
		if i == 77 {
			labels = append(labels, "priority: urgent")
		}
		n := f.add(fakeIssue{title: "T", body: criteria, labels: labels, pr: pr})
		switch {
		case pr:
		case i == 77:
			urgent = n
		default:
			want = append(want, "AFM-"+itoa(n))
		}
	}
	f.add(fakeIssue{title: "elsewhere", body: criteria, labels: []string{"status: In Progress"}})
	f.add(fakeIssue{title: "closed", body: criteria, labels: []string{"status: Todo"}, state: "closed"})
	tr := newTracker(t, f)
	set, err := tr.ListReady(context.Background(), tracker.Query{Team: "AFM", State: "Todo"})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	want = append([]string{"AFM-" + itoa(urgent)}, want...)
	if got := keys(set.Ready); !slices.Equal(got, want) {
		t.Fatalf("ready = %d tickets %v,\nwant %d %v", len(got), got, len(want), want)
	}
	if f.count("GET repos/o/r/issues?") != 2 {
		t.Errorf("listing took %d pages, want 2", f.count("GET repos/o/r/issues?"))
	}
	if f.count("GET repos/o/r/issues/") != 0 {
		t.Errorf("issues with no blockers had their blockers read: %v", f.calls)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestListReadySortsByTheSharedRules(t *testing.T) {
	t.Parallel()
	f := newFake()
	open := f.add(fakeIssue{title: "open blocker", labels: []string{"status: In Progress"}})
	done := f.add(fakeIssue{title: "done blocker", state: "closed", reason: "completed"})
	wont := f.add(fakeIssue{title: "won't do blocker", state: "closed", reason: "not_planned"})
	ready := f.add(fakeIssue{title: "ready", body: criteria, labels: []string{"status: Todo"}, blockedBy: []int{done}})
	blocked := f.add(fakeIssue{title: "blocked", body: criteria, labels: []string{"status: Todo"}, blockedBy: []int{open, done}})
	held := f.add(fakeIssue{title: "held", body: "no criteria", labels: []string{"status: Todo"}, blockedBy: []int{open}})
	freed := f.add(fakeIssue{title: "freed", body: criteria, labels: []string{"status: Todo"}, blockedBy: []int{wont}, noDepsCount: true})
	tr := newTracker(t, f)
	set, err := tr.ListReady(context.Background(), tracker.Query{State: "Todo"})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	k := tr.Key
	if got := keys(set.Ready); !slices.Equal(got, []string{k(ready), k(freed)}) {
		t.Errorf("ready = %v", got)
	}
	if len(set.Blocked) != 1 || set.Blocked[0].Key != k(blocked) || !slices.Equal(set.Blocked[0].By, []string{k(open)}) {
		t.Errorf("blocked = %+v", set.Blocked)
	}
	if len(set.Held) != 1 || set.Held[0].Key != k(held) || set.Held[0].Reason != tracker.ReasonNoCriteria {
		t.Errorf("held = %+v", set.Held)
	}
	if !slices.Equal(set.Closed[k(freed)], []string{k(wont)}) {
		t.Errorf("closed = %v, want %s freed by %s", set.Closed, k(freed), k(wont))
	}
	if !slices.Equal(set.Linked[k(blocked)], []string{k(open), k(done)}) {
		t.Errorf("linked = %v", set.Linked)
	}
}

func TestListReadyByMilestone(t *testing.T) {
	t.Parallel()
	f := newFake()
	f.milestones = []milestone{{Number: 1, Title: "Payments"}, {Number: 2, Title: "Other"}}
	in := f.add(fakeIssue{title: "in", body: criteria, labels: []string{"status: Todo"}, milestone: 1})
	f.add(fakeIssue{title: "out", body: criteria, labels: []string{"status: Todo"}, milestone: 2})
	f.add(fakeIssue{title: "none", body: criteria, labels: []string{"status: Todo"}})
	tr := newTracker(t, f)
	ctx := context.Background()
	set, err := tr.ListReady(ctx, tracker.Query{State: "Todo", Project: "payments"})
	if err != nil || !slices.Equal(keys(set.Ready), []string{tr.Key(in)}) {
		t.Fatalf("ListReady(Payments) = %v, %v", keys(set.Ready), err)
	}
	set, err = tr.ListReady(ctx, tracker.Query{State: "Todo", Project: "Missing"})
	if err != nil || len(set.Ready)+len(set.Blocked)+len(set.Held) != 0 {
		t.Fatalf("ListReady of a milestone the repo lacks = %+v, %v; want nothing", set, err)
	}
	if _, err := tr.ListReady(ctx, tracker.Query{Team: "XYZ", State: "Todo"}); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("ListReady of another team = %v, want ErrNotFound", err)
	}
}

func TestListReadyOfDoneAndClosedStatuses(t *testing.T) {
	t.Parallel()
	f := newFake()
	done := f.add(fakeIssue{title: "done", body: criteria, state: "closed", reason: "completed"})
	wont := f.add(fakeIssue{title: "wont", body: criteria, state: "closed", reason: "not_planned"})
	tr := newTracker(t, f)
	for status, want := range map[string]int{"Done": done, "Won't Do": wont} {
		set, err := tr.ListReady(context.Background(), tracker.Query{State: status})
		if err != nil || !slices.Equal(keys(set.Ready), []string{tr.Key(want)}) {
			t.Errorf("ListReady(%s) = %v, %v; want %s", status, keys(set.Ready), err, tr.Key(want))
		}
	}
}

func TestListReadyOfPickedKeys(t *testing.T) {
	t.Parallel()
	f := newFake()
	f.milestones = []milestone{{Number: 1, Title: "Payments"}}
	ready := f.add(fakeIssue{title: "ready", body: criteria, labels: []string{"status: Todo"}, milestone: 1})
	moving := f.add(fakeIssue{title: "moving", body: criteria, labels: []string{"status: In Progress"}})
	pr := f.add(fakeIssue{title: "pr", pr: true, labels: []string{"status: Todo"}})
	tr := newTracker(t, f)
	k := tr.Key
	set, err := tr.ListReady(context.Background(), tracker.Query{State: "Todo", Keys: []string{k(ready), k(moving), k(pr), "AFM-99", "XYZ-1", k(ready)}})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if len(set.Ready) != 1 || set.Ready[0].Key != k(ready) || set.Ready[0].Project != "Payments" || set.Ready[0].Status != "Todo" {
		t.Errorf("ready = %+v", set.Ready)
	}
	var left []string
	for _, l := range set.LeftOut {
		left = append(left, l.Key)
	}
	if !slices.Equal(left, []string{k(moving), k(pr), "AFM-99", "XYZ-1"}) {
		t.Errorf("left out = %v", left)
	}
}

func TestAFailingBlockerListFailsTheList(t *testing.T) {
	t.Parallel()
	f := newFake()
	b := f.add(fakeIssue{title: "b"})
	f.add(fakeIssue{title: "a", body: criteria, labels: []string{"status: Todo"}, blockedBy: []int{b}})
	boom := errors.New("boom")
	f.fail["GET issues/dependencies/blocked_by"] = boom
	tr := newTracker(t, f)
	if _, err := tr.ListReady(context.Background(), tracker.Query{State: "Todo"}); !errors.Is(err, boom) {
		t.Fatalf("ListReady = %v, want boom: a blocker afm cannot read could make a blocked ticket look ready", err)
	}
}

func TestAListThatNeverEndsFails(t *testing.T) {
	t.Parallel()
	_, err := listAll[int](context.Background(), endless{}, "x")
	if err == nil {
		t.Fatal("listAll of an endless list succeeded")
	}
}

type endless struct{}

func (endless) Call(_ context.Context, _, _ string, _, out any) error {
	full := make([]int, perPage)
	*(out.(*[]int)) = full
	return nil
}
