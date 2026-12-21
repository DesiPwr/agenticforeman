package plan

import (
	"slices"
	"testing"
)

// XY-4543 joined the run writing the
// statement-module contract that XY-4074's open pull request already used,
// and the plan made XY-4074 wait for it and put XY-4543 first. A ticket that
// joins while another's pull request is open goes after it: the open one
// waits on none of its contracts, and the build order puts the joiner after.
func TestATicketJoiningWhileAPullRequestIsOpenGoesAfterIt(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{
		{Key: "XY-4074", Consumes: []string{"statement-module"}},
		{Key: "XY-4082", Consumes: []string{"statement-module"}},
		{Key: "XY-4543", Produces: []string{"statement-module"}, JoinedAfter: []string{"XY-4074"}},
	}, nil)
	open, _ := p.Ticket("XY-4074")
	if len(open.WaitsForContracts) != 0 {
		t.Errorf("XY-4074 waits for contracts %v, want none: its pull request was open when XY-4543 joined", open.WaitsForContracts)
	}
	if other, _ := p.Ticket("XY-4082"); !slices.Equal(other.WaitsForContracts, []string{"statement-module"}) {
		t.Errorf("XY-4082 waits for contracts %v, want statement-module: it had no pull request open", other.WaitsForContracts)
	}
	if i, j := slices.Index(p.Order, "XY-4074"), slices.Index(p.Order, "XY-4543"); i > j {
		t.Errorf("order = %v, want XY-4074 before XY-4543, which joined while its pull request was open", p.Order)
	}
	if !p.OpenWhenJoined("XY-4074", "XY-4543") || p.OpenWhenJoined("XY-4082", "XY-4543") || p.OpenWhenJoined("XY-4543", "XY-4074") {
		t.Error("OpenWhenJoined does not say XY-4543 joined while only XY-4074's pull request was open")
	}
}

// A joiner after a ticket that itself joined late goes after both.
func TestAJoinerGoesAfterEveryOpenPullRequestEvenAnEarlierJoiner(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{
		{Key: "A-1", Size: SizeL},
		{Key: "A-2", Size: SizeL, JoinedAfter: []string{"A-1"}},
		{Key: "A-3", Produces: []string{"x"}, Size: SizeS, JoinedAfter: []string{"A-1", "A-2"}},
	}, nil)
	if !slices.Equal(p.Order, []string{"A-1", "A-2", "A-3"}) {
		t.Errorf("order = %v, want A-1, A-2, A-3", p.Order)
	}
}
