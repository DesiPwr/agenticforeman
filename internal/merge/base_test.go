package merge

import (
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// A base whose only non-passing checks were cancelled is not red: afm says
// its CI was cancelled and merges as on a green base. A check that failed
// still makes it red, whatever else was cancelled.
func TestBaseRedOrCancelled(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		checks    github.Checks
		red       string
		cancelled string
		stale     bool
	}{
		{name: "only cancelled", checks: github.Checks{Total: 3, Failing: []string{"sonar"}, Cancelled: []string{"sonar"}},
			cancelled: "main's CI was cancelled on 60e53f1 (sonar), so afm does not call it red and merges into it as on a green base", stale: true},
		{name: "cancelled and failed", checks: github.Checks{Total: 3, Failing: []string{"sonar", "lint"}, Cancelled: []string{"sonar"}},
			red: "main is red: CI failed on 60e53f1 (lint); until it is green, afm merges into main only a pull request whose CI passed on its red tip"},
		{name: "failed only", checks: github.Checks{Total: 3, Failing: []string{"lint"}},
			red: "main is red: CI failed on 60e53f1 (lint); until it is green, afm merges into main only a pull request whose CI passed on its red tip"},
		{name: "all passed", checks: github.Checks{Total: 3}, stale: true},
		{name: "cancelled while another still runs", checks: github.Checks{Total: 3, Pending: 1, Failing: []string{"sonar"}, Cancelled: []string{"sonar"}}, stale: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := Base{Ref: "main", Tip: "60e53f17", Behind: 1, Checks: tt.checks}
			if got := b.Red(); got != tt.red {
				t.Errorf("Red = %q, want %q", got, tt.red)
			}
			if got := b.Cancelled(); got != tt.cancelled {
				t.Errorf("Cancelled = %q, want %q", got, tt.cancelled)
			}
			if got := b.Stale(); got != tt.stale {
				t.Errorf("Stale = %v, want %v", got, tt.stale)
			}
		})
	}
}
