package plan

import (
	"slices"
	"testing"
)

// Each order the architect infers, a ticket building on another's
// code or using a contract another writes, is one tracker blocks link to
// write, the producer blocking the consumer. A conflict set is no order and
// gains none; an order the tracker already links gains none; and one whose
// tracker link runs the other way is reported, never written.
func TestOrderToLinkIsTheInferredOrderTheTrackerLacks(t *testing.T) {
	t.Parallel()
	api := []Surface{{Name: "api", Contract: "docs/api.md"}}
	table := []Surface{{Name: "table"}}
	tests := []struct {
		name      string
		surfaces  []Surface
		tickets   []Ticket
		write     []OrderLink
		disagrees []OrderLink
	}{
		{
			// A contract wait ends when the contract is frozen; a
			// blocks link would make it wait for the producer to merge.
			name:     "a consumer of a producer's contract gains none",
			surfaces: api,
			tickets:  []Ticket{{Key: "DEV-1", Produces: []string{"api"}}, {Key: "DEV-2", Consumes: []string{"api"}}},
		},
		{
			name:    "a ticket building on another's code gains one link",
			tickets: []Ticket{{Key: "DEV-1"}, {Key: "DEV-2", BuildsOn: []string{"DEV-1"}}},
			write:   []OrderLink{{Blocker: "DEV-1", Ticket: "DEV-2", Kind: OrderBuildsOn, Why: "DEV-2 builds on DEV-1's code, which must merge first"}},
		},
		{
			name:     "a ticket building on a producer's code and using its contract gains one link, for the code",
			surfaces: api,
			tickets:  []Ticket{{Key: "DEV-1", Produces: []string{"api"}}, {Key: "DEV-2", Consumes: []string{"api"}, BuildsOn: []string{"DEV-1"}}},
			write:    []OrderLink{{Blocker: "DEV-1", Ticket: "DEV-2", Kind: OrderBuildsOn, Why: "DEV-2 builds on DEV-1's code, which must merge first"}},
		},
		{
			name:     "a conflict set gains none",
			surfaces: table,
			tickets:  []Ticket{{Key: "DEV-1", Produces: []string{"table"}}, {Key: "DEV-2", Produces: []string{"table"}}},
		},
		{
			name:    "an order the tracker links already gains none",
			tickets: []Ticket{{Key: "DEV-1"}, {Key: "DEV-2", DependsOn: []string{"DEV-1"}, BuildsOn: []string{"DEV-1"}}},
		},
		{
			name:      "a tracker link the other way is reported, not reversed",
			tickets:   []Ticket{{Key: "DEV-1", DependsOn: []string{"DEV-2"}}, {Key: "DEV-2", BuildsOn: []string{"DEV-1"}}},
			disagrees: []OrderLink{{Blocker: "DEV-1", Ticket: "DEV-2", Kind: OrderBuildsOn, Why: "DEV-2 builds on DEV-1's code, which must merge first"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			write, disagrees := Derive(tt.surfaces, tt.tickets, nil).OrderToLink()
			if !slices.Equal(write, tt.write) || !slices.Equal(disagrees, tt.disagrees) {
				t.Errorf("OrderToLink = %+v, disagreeing %+v; want %+v, disagreeing %+v", write, disagrees, tt.write, tt.disagrees)
			}
		})
	}
}

// A disagreement reads as the plan's order against the tracker's link.
func TestOrderLinkDisagreementSaysBothOrders(t *testing.T) {
	t.Parallel()
	o := OrderLink{Blocker: "DEV-1", Ticket: "DEV-2", Why: "DEV-2 builds on DEV-1's code"}
	want := "The plan has DEV-2 wait for DEV-1 (DEV-2 builds on DEV-1's code), but the tracker has DEV-2 blocks DEV-1; afm left the tracker link as it is"
	if got := o.Disagreement(); got != want {
		t.Errorf("Disagreement = %q, want %q", got, want)
	}
	if got := o.Link(); got != "DEV-1 blocks DEV-2" {
		t.Errorf("Link = %q, want DEV-1 blocks DEV-2", got)
	}
}

// A link afm wrote for a contract wait, as v0.1.114 did, is known
// by its recorded reason, so it is not read back as a blocker. One afm
// wrote for code that must merge first, one it failed to write, and one it
// never wrote, such as a person's, are not.
func TestContractLinkIsAfmsOwnLinkForAContractWait(t *testing.T) {
	t.Parallel()
	p := Plan{OrderLinks: []OrderLink{
		{Blocker: "XY-4767", Ticket: "XY-4769", Why: "XY-4769 uses the platform.role-grant-gates contract, which XY-4767 writes"},
		{Blocker: "XY-4766", Ticket: "XY-4769", Kind: OrderContract, Why: "XY-4769 uses the api contract, which XY-4766 writes"},
		{Blocker: "XY-4768", Ticket: "XY-4772", Kind: OrderBuildsOn, Why: "XY-4772 builds on XY-4768's code, which must merge first"},
		{Blocker: "XY-4771", Ticket: "XY-4772", Why: "XY-4772 uses the api contract, which XY-4771 writes", Error: "HTTP 500"},
	}}
	tests := []struct {
		blocker, ticket string
		want            bool
	}{
		{"XY-4767", "XY-4769", true},
		{"XY-4766", "XY-4769", true},
		{"XY-4768", "XY-4772", false},
		{"XY-4771", "XY-4772", false},
		{"XY-4769", "XY-4767", false},
		{"XY-1", "XY-4769", false},
	}
	for _, tt := range tests {
		if got := p.ContractLink(tt.blocker, tt.ticket); got != tt.want {
			t.Errorf("ContractLink(%s, %s) = %v, want %v", tt.blocker, tt.ticket, got, tt.want)
		}
	}
	// A link an earlier run of the epic wrote is afm's too.
	later := Plan{EarlierContractLinks: p.OrderLinks}
	for _, tt := range tests {
		if got := later.ContractLink(tt.blocker, tt.ticket); got != tt.want {
			t.Errorf("a later run's ContractLink(%s, %s) = %v, want %v", tt.blocker, tt.ticket, got, tt.want)
		}
	}
}
