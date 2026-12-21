package app

import "testing"

// Ready for QA and the statuses after it are past a QA bounce; QA failed
// and afm's statuses before done are not.
func TestPastQA(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status string
		want   bool
	}{
		{"Ready for QA", true},
		{"ready for qa", true},
		{"In QA", true},
		{"QA Passed", true},
		{"Done", true},
		{"Closed", true},
		{"Resolved", true},
		{"QA Failed", false},
		{"QA failed again", false},
		{"To Do", false},
		{"In Progress", false},
		{"Code Review", false},
		{"Blocked", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := pastQA(tt.status, "Ready for QA", "QA Failed"); got != tt.want {
			t.Errorf("pastQA(%q) = %v, want %v", tt.status, got, tt.want)
		}
	}
}
