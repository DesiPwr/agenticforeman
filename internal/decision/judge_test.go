package decision

import (
	"strings"
	"testing"
)

// afm applies a ticket request itself only when the architect read it as
// a follow-up, a cleanup or a move inside one epic that changes no
// requirement clause; the shape of the request is checked in code, not
// taken from the reply.
func TestAppliesItself(t *testing.T) {
	t.Parallel()
	follow := Request{Ticket: "DEV-1", Summary: "Rename the helper", Criteria: []string{"helper is renamed"}}
	move := Request{Ticket: "XY-4073", Summary: "Move it", Criterion: orbit, MoveTo: []string{"XY-4080"}}
	split := Request{Ticket: "DEV-1", Summary: "Export", Criterion: "It exports CSV"}
	tests := []struct {
		name     string
		r        Request
		j        Judgement
		sameEpic bool
		want     bool
		why      string
	}{
		{"a cleanup ticket", follow, Judgement{Kind: JudgedCleanup, Reason: "tidy-up"}, true, true, "cleanup"},
		{"a follow-up ticket", follow, Judgement{Kind: JudgedFollowUp, Reason: "later work"}, false, true, "follow-up"},
		{"a move in one epic", move, Judgement{Kind: JudgedMove, Reason: "belongs there"}, true, true, "same epic"},
		{"a split in one epic", split, Judgement{Kind: JudgedMove, Reason: "own ticket"}, true, true, "same epic"},
		{"a move across epics", move, Judgement{Kind: JudgedMove, Reason: "x"}, false, false, "another epic"},
		{"a requirement change", follow, Judgement{Kind: JudgedCleanup, ChangesRequirement: true, Reason: "x"}, true, false, "requirement"},
		{"a follow-up that moves a criterion", move, Judgement{Kind: JudgedFollowUp, Reason: "x"}, true, false, "moves a criterion"},
		{"a move that moves nothing", follow, Judgement{Kind: JudgedMove, Reason: "x"}, true, false, "moves no criterion"},
		{"one it cannot place", follow, Judgement{Kind: JudgedOther, Reason: "unsure"}, true, false, "could not place"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, why := AppliesItself(tt.r, tt.j, tt.sameEpic)
			if got != tt.want || !strings.Contains(why, tt.why) {
				t.Errorf("AppliesItself = %v, %q; want %v naming %q", got, why, tt.want, tt.why)
			}
		})
	}
}

// A judgement's recommendation must be one of the request's options, with
// a reason.
func TestCheckJudgement(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		j  Judgement
		ok bool
	}{
		{Judgement{Kind: JudgedMove, Recommended: RequestApply, Reason: "fits"}, true},
		{Judgement{Kind: JudgedOther, Recommended: RequestAsk, Reason: "unsure"}, true},
		{Judgement{Kind: "rewrite", Recommended: 1, Reason: "x"}, false},
		{Judgement{Kind: JudgedMove, Recommended: 4, Reason: "x"}, false},
		{Judgement{Kind: JudgedMove, Recommended: 1}, false},
	} {
		if err := CheckJudgement(tt.j); (err == nil) != tt.ok {
			t.Errorf("CheckJudgement(%+v) = %v, want ok %v", tt.j, err, tt.ok)
		}
	}
}
