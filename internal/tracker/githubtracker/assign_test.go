package githubtracker

import (
	"context"
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func TestAssignAs(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		assignees    []string
		unassignable string
		want         string
		err          error
	}{
		"its first assignee": {assignees: []string{"ann", "bob"}, want: "ann"},
		"nobody to copy":     {err: tracker.ErrNoAssignee},
		"GitHub drops them":  {assignees: []string{"ann"}, unassignable: "ann", err: tracker.ErrReadBack},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake()
			f.add(fakeIssue{title: "Epic", assignees: tt.assignees})
			f.add(fakeIssue{title: "New"})
			f.unassignable[tt.unassignable] = true
			got, err := newTracker(t, f).AssignAs(context.Background(), "AFM-2", "AFM-1")
			if !errors.Is(err, tt.err) {
				t.Fatalf("AssignAs error = %v, want %v", err, tt.err)
			}
			if err == nil && got.Assignee != tt.want {
				t.Errorf("assignee = %q, want %q", got.Assignee, tt.want)
			}
		})
	}
}

func TestRouterAssignAs(t *testing.T) {
	t.Parallel()
	f := newFake()
	f.add(fakeIssue{title: "Epic", assignees: []string{"ann"}})
	f.add(fakeIssue{title: "New"})
	r := NewRouter(testConfig(), func(string) (API, error) { return f, nil },
		func(context.Context, string) (string, error) { return "o/r", nil })
	got, err := r.AssignAs(context.Background(), "AFM-2", "AFM-1")
	if err != nil || got.Assignee != "ann" {
		t.Fatalf("AssignAs = %q, %v; want ann", got.Assignee, err)
	}
	if _, err := r.AssignAs(context.Background(), "AFM-2", "XYZ-1"); !errors.Is(err, tracker.ErrUnsupported) {
		t.Errorf("AssignAs across repositories = %v, want ErrUnsupported", err)
	}
}
