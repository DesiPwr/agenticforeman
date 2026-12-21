package plan

import (
	"fmt"
	"slices"
	"strings"
)

// The order the architect infers lived only in the plan, so the team saw
// only the orders already linked in the tracker. Once the plan is approved,
// afm writes each wait on code that must merge first as a tracker blocks
// link. A wait on a contract is not one: it ends when the
// contract is frozen, and a blocks link read back would turn it into a wait
// for the writer to merge.

// Why afm wrote an order link: the ticket builds on the blocker's code, or
// depends on it otherwise. OrderContract is a ticket using a contract the
// blocker writes, which afm no longer links, kept to recognise the links
// it wrote before.
const (
	OrderBuildsOn  = "builds_on"
	OrderDependsOn = "depends_on"
	OrderContract  = "contract"
)

// OrderLink is a tracker blocks link for an order the plan infers: Blocker
// merges before Ticket, for the reason Kind names and Why says. Error is
// why writing it failed, empty once written.
type OrderLink struct {
	Blocker string `json:"blocker"`
	Ticket  string `json:"ticket"`
	Kind    string `json:"kind,omitempty"`
	Why     string `json:"why"`
	Error   string `json:"error,omitempty"`
}

// Link is the link as a person reads it, "B blocks A".
func (o OrderLink) Link() string { return o.Blocker + " blocks " + o.Ticket }

// Disagreement says, for an order whose tracker link runs the other way,
// both orders and that the tracker's was kept.
func (o OrderLink) Disagreement() string {
	return fmt.Sprintf("The plan has %s wait for %s (%s), but the tracker has %s blocks %s; afm left the tracker link as it is",
		o.Ticket, o.Blocker, o.Why, o.Ticket, o.Blocker)
}

// contractWait reports whether the link was written for a contract wait.
// A link v0.1.114 wrote has no kind, so its recorded why says it.
func (o OrderLink) contractWait() bool {
	if o.Kind != "" {
		return o.Kind == OrderContract
	}
	return strings.Contains(o.Why, " contract, which ")
}

// ContractLink reports whether afm wrote blocker blocking key in the
// tracker for a contract wait, so it is not read back as a blocker: key
// waits for the contract to be frozen, not for blocker to merge. A link
// afm did not write, as a person's, is not one; one an earlier run of the
// epic wrote is.
func (p Plan) ContractLink(blocker, key string) bool {
	is := func(o OrderLink) bool {
		return o.Blocker == blocker && o.Ticket == key && o.Error == "" && o.contractWait()
	}
	return slices.ContainsFunc(p.OrderLinks, is) || slices.ContainsFunc(p.EarlierContractLinks, is)
}

// ContractLinks are the links the plan records afm writing for contract
// waits, its own and those earlier runs wrote.
func (p Plan) ContractLinks() []OrderLink {
	var out []OrderLink
	for _, o := range slices.Concat(p.OrderLinks, p.EarlierContractLinks) {
		if o.Error == "" && o.contractWait() && !slices.ContainsFunc(out, func(x OrderLink) bool { return x.Blocker == o.Blocker && x.Ticket == o.Ticket }) {
			out = append(out, o)
		}
	}
	return out
}

// OrderToLink is each wait on code that must merge first the tracker does
// not link yet, to write as a blocks link, and each the tracker links the
// other way, to report and leave as it is. An order the tracker links
// already, a contract wait, a conflict set, which keeps tickets apart in no
// order, and a pair each waiting for the other give neither.
func (p Plan) OrderToLink() (write, disagrees []OrderLink) {
	for _, key := range p.Order {
		for _, b := range p.WaitsFor(key) {
			kind, why := p.orderWhy(key, b)
			o := OrderLink{Blocker: b, Ticket: key, Kind: kind, Why: why}
			switch {
			case p.trackerLinks(b, key):
			case p.trackerLinks(key, b):
				disagrees = append(disagrees, o)
			case slices.Contains(p.MergesAfter(b), key):
			default:
				write = append(write, o)
			}
		}
	}
	return write, disagrees
}

// trackerLinks reports whether the tracker had blocker blocking key when
// key was planned. A split part's blockers are its source ticket's, which
// the tracker does not link to it.
func (p Plan) trackerLinks(blocker, key string) bool {
	e, ok := p.Ticket(key)
	return ok && !p.splitPart(key) && slices.Contains(e.DependsOn, blocker)
}

// orderWhy is why key merges after other, as a kind and in plain words
// that say other's code must merge first.
func (p Plan) orderWhy(key, other string) (string, string) {
	e, _ := p.Ticket(key)
	if slices.Contains(e.BuildsOn, other) {
		return OrderBuildsOn, fmt.Sprintf("%s builds on %s's code, which must merge first", key, other)
	}
	return OrderDependsOn, fmt.Sprintf("%s depends on %s, which must merge first", key, other)
}
