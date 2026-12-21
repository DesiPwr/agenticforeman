package merge

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// A pull request fixes red main when its CI passed on a head holding the
// red tip: it may merge while every other one into that base is held
// .
func TestAssessSaysWhichPullRequestFixesRedMain(t *testing.T) {
	red := github.Checks{Total: 1, Failing: []string{"test"}}
	tests := []struct {
		name string
		set  func(*Facts)
		want bool
	}{
		{name: "green on a green base", set: func(f *Facts) { f.Base = Base{Ref: "main", Tip: "t2"} }},
		{name: "green on the red tip", set: func(f *Facts) { f.Base = Base{Ref: "main", Tip: "t2", Checks: red} }, want: true},
		{name: "green on an older base than the red tip", set: func(f *Facts) {
			f.Base = Base{Ref: "main", Tip: "t2", Behind: 1, Checks: red}
		}},
		{name: "CI running on the red tip", set: func(f *Facts) {
			f.Base, f.Checks = Base{Ref: "main", Tip: "t2", Checks: red}, github.Checks{Total: 3, Pending: 1}
		}},
		{name: "CI failed on the red tip", set: func(f *Facts) {
			f.Base, f.Checks = Base{Ref: "main", Tip: "t2", Checks: red}, github.Checks{Total: 3, Failing: []string{"test"}}
		}},
		{name: "base unread", set: func(f *Facts) { f.Base = Base{} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := readyFacts()
			tt.set(&f)
			if got := f.FixesRed(); got != tt.want {
				t.Errorf("FixesRed() = %v, want %v", got, tt.want)
			}
			if got := Assess(f).FixesRed; got != tt.want {
				t.Errorf("Assess(...).FixesRed = %v, want %v", got, tt.want)
			}
		})
	}
}

// While main is red, a pull request whose CI passed on a head holding the
// red tip merges: it cannot make main worse, and may fix it.
func TestMergeAPullRequestGreenOnTheRedTip(t *testing.T) {
	h, tk, p := world()
	h.checks["t1"] = github.Checks{Total: 2, Failing: []string{"integration"}}
	if _, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash); err != nil {
		t.Fatalf("Merge: %v; its CI passed on main's red tip", err)
	}
	if len(h.merged) != 1 {
		t.Errorf("merged %q, want the pull request merged", h.merged)
	}
}
