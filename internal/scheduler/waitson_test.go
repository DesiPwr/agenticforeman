package scheduler

import (
	"slices"
	"testing"
)

// The merge line reads back every ticket a waiting ticket waits on, of
// every kind it was held or queued with, saying how.
func TestWaitsOnReadsEveryKindOfWait(t *testing.T) {
	t.Parallel()
	tests := []struct {
		waits string
		want  []Wait
	}{
		{waits: MergeWaitText([]string{"DEV-1", "DEV-2"}), want: []Wait{
			{Key: "DEV-1", Says: "waits for DEV-1 to merge"}, {Key: "DEV-2", Says: "waits for DEV-2 to merge"},
		}},
		{waits: BlockerWaitText([]string{"XY-4169", "XY-4170"}), want: []Wait{
			{Key: "XY-4169", Says: "waits for its blocker XY-4169"}, {Key: "XY-4170", Says: "waits for its blocker XY-4170"},
		}},
		{waits: BlockerWaitText([]string{"XY-5051 (outside this run)", "XY-1"}), want: []Wait{
			{Key: "XY-5051", Says: "waits for its blocker XY-5051"}, {Key: "XY-1", Says: "waits for its blocker XY-1"},
		}},
		{waits: ConflictWaitText("DEV-1", "screen"), want: []Wait{
			{Key: "DEV-1", Says: "waits for DEV-1: they share the surface screen"},
		}},
		{waits: "waits for XY-4745 (run 24), XY-1 to merge", want: []Wait{
			{Key: "XY-4745", Says: "waits for XY-4745 to merge"}, {Key: "XY-1", Says: "waits for XY-1 to merge"},
		}},
		{waits: describeWaits(nil)},
		{waits: "waits for api, held by DEV-3; waits for db, held by DEV-4", want: []Wait{
			{Key: "DEV-3", Says: "waits for api, held by DEV-3"}, {Key: "DEV-4", Says: "waits for db, held by DEV-4"},
		}},
		{waits: "waits for a frozen contract on api"},
		{waits: "waiting for  to merge"},
		{waits: ""},
	}
	for _, tt := range tests {
		if got := WaitsOn(tt.waits); !slices.Equal(got, tt.want) {
			t.Errorf("WaitsOn(%q) = %+v, want %+v", tt.waits, got, tt.want)
		}
	}
}

// PlanHolds is true only for a ticket its plan holds back: behind its
// blockers or its conflict set, not a lease, a merge or nothing.
func TestPlanHolds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		waits string
		want  bool
	}{
		{BlockerWaitText([]string{"DEV-1", "DEV-2"}), true},
		{ConflictWaitText("DEV-1", "the schema"), true},
		{"", false},
		{"waits for contract api, held by DEV-34", false},
		{"waiting for DEV-108 to merge", false},
	}
	for _, c := range cases {
		if got := PlanHolds(c.waits); got != c.want {
			t.Errorf("PlanHolds(%q) = %v, want %v", c.waits, got, c.want)
		}
	}
}
