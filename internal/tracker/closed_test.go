package tracker

import "testing"

func TestClosed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status, done string
		closed       bool
	}{
		{"Done", "Done", true},
		{"Done", "Ready for QA", true},
		{"Ready for QA", "Ready for QA", true},
		{"ready for qa", "Ready for QA", true},
		{"WONT DO", "Done", true},
		{"Won't Do", "Done", true},
		{"Canceled", "Done", true},
		{"Cancelled", "Done", true},
		{"Duplicate", "Done", true},
		{"Closed", "Done", true},
		{"Todo", "Done", false},
		{"In Progress", "Ready for QA", false},
		{"In Review", "Ready for QA", false},
		{"Ready for QA", "Done", false},
		{"", "", false},
	}
	for _, tt := range tests {
		if got := Closed(tt.status, tt.done); got != tt.closed {
			t.Errorf("Closed(%q, %q) = %v, want %v", tt.status, tt.done, got, tt.closed)
		}
	}
}
