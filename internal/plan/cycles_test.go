package plan

import (
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// orbit is the 6 Dec ORBIT plan: XY-4066 and XY-4073 each use the contract
// the other writes; XY-4067 only uses XY-4073's.
func orbit() Plan {
	return Derive(nil, []Ticket{
		{Key: "XY-4066", Produces: []string{"orbit.statement-module"}, Consumes: []string{"orbit.chargeback-module"}},
		{Key: "XY-4067", Consumes: []string{"orbit.chargeback-module"}},
		{Key: "XY-4073", Produces: []string{"orbit.chargeback-module"}, Consumes: []string{"orbit.statement-module"}},
	}, nil)
}

func TestContractOf(t *testing.T) {
	t.Parallel()
	p := orbit()
	tests := []struct{ key, other, want string }{
		{"XY-4066", "XY-4073", "orbit.chargeback-module"},
		{"XY-4073", "XY-4066", "orbit.statement-module"},
		{"XY-4067", "XY-4073", "orbit.chargeback-module"},
		{"XY-4073", "XY-4067", ""},
		{"XY-4066", "XY-4066", ""},
		{"XY-9", "XY-4073", ""},
	}
	for _, tt := range tests {
		if got := p.ContractOf(tt.key, tt.other); got != tt.want {
			t.Errorf("ContractOf(%s, %s) = %q, want %q", tt.key, tt.other, got, tt.want)
		}
	}
}

// The planner flags a pair of tickets that write contracts for each other
// when the plan is made, so a person can split the cycle before building;
// afm plan --show lists it.
func TestThePlanFlagsTicketsThatWriteContractsForEachOther(t *testing.T) {
	t.Parallel()
	// XY-4073 writes the contract XY-4067 uses too, so it is first in build order.
	want := "XY-4073 and XY-4066 write contracts for each other: XY-4073 uses orbit.statement-module, " +
		"which XY-4066 writes, and XY-4066 uses orbit.chargeback-module, which XY-4073 writes; " +
		"afm starts XY-4073 first, as it is earliest in build order: it writes its own contract, which the others wait for"
	if got := orbit().ContractCycles(); !slices.Equal(got, []string{want}) {
		t.Errorf("ContractCycles = %q, want %q", got, want)
	}
	out := Format(store.Run{ID: 1, Epic: "ORBIT"}, orbit(), store.Plan{}, nil)
	if !strings.Contains(out, "Contract cycles (afm starts the ticket named in each first") || !strings.Contains(out, "  "+want+"\n") {
		t.Errorf("plan shows:\n%s\nwant the contract cycle flagged", out)
	}
	none := Derive(nil, []Ticket{{Key: "DEV-1", Produces: []string{"api"}}, {Key: "DEV-2", Consumes: []string{"api"}}}, nil)
	if got := none.ContractCycles(); len(got) != 0 {
		t.Errorf("a producer and its consumer: ContractCycles = %q, want none", got)
	}
	if out := Format(store.Run{ID: 1}, none, store.Plan{}, nil); strings.Contains(out, "Contract cycles") {
		t.Errorf("plan without a cycle shows:\n%s", out)
	}
}

// A loop of three contract waits is a contract cycle too, and the plan
// says which ticket afm starts first.
func TestThePlanFlagsALoopOfThreeContracts(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{
		{Key: "DEV-1", Produces: []string{"a"}, Consumes: []string{"c"}},
		{Key: "DEV-2", Produces: []string{"b"}, Consumes: []string{"a"}},
		{Key: "DEV-3", Produces: []string{"c"}, Consumes: []string{"b"}},
	}, nil)
	first := p.Order[0]
	got := p.ContractCycles()
	if len(got) != 1 {
		t.Fatalf("ContractCycles = %q, want one loop", got)
	}
	for _, want := range []string{"write contracts in a loop: ", "DEV-1 uses c, which DEV-3 writes", "DEV-2 uses a, which DEV-1 writes",
		"DEV-3 uses b, which DEV-2 writes", "; afm starts " + first + " first, as it is earliest in build order"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("ContractCycles = %q, want %q", got[0], want)
		}
	}
	if !strings.HasPrefix(got[0], first+", ") {
		t.Errorf("ContractCycles = %q, want it to start with %s, first in build order", got[0], first)
	}
}
