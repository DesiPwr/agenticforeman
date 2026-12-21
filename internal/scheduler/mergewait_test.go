package scheduler

import (
	"slices"
	"testing"
)

// The merge line reads back the tickets a held ticket waits for to merge
// from the words it was held with, and nothing from any other wait
func TestWaitsToMergeReadsMergeWaitText(t *testing.T) {
	t.Parallel()
	tests := []struct {
		waits string
		want  []string
	}{
		{waits: MergeWaitText([]string{"XY-4075"}), want: []string{"XY-4075"}},
		{waits: MergeWaitText([]string{"DEV-1", "DEV-2"}), want: []string{"DEV-1", "DEV-2"}},
		{waits: "waits for its blocker XY-4169, XY-4170"},
		{waits: "waits for a frozen contract on api"},
		{waits: "waiting for  to merge"},
		{waits: ""},
	}
	for _, tt := range tests {
		if got := WaitsToMerge(tt.waits); !slices.Equal(got, tt.want) {
			t.Errorf("WaitsToMerge(%q) = %q, want %q", tt.waits, got, tt.want)
		}
	}
}
