package plan

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ContractRelease is an operator's release of one ticket's wait on a
// contract another writes: the ticket merges without waiting for
// the writer, as when it only adds beside what the writer changes. It is
// recorded with the plan like an overlap class.
type ContractRelease struct {
	Ticket string `json:"ticket"`
	Writer string `json:"writer"`
	Why    string `json:"why"`
	By     string `json:"by,omitempty"`
}

// WithContractRelease is the plan with r recorded, replacing any earlier
// release of the same pair; the plan it is made from is left as it was. A
// pair where the ticket uses no contract the writer writes, and one with no
// why, are refused.
func (p Plan) WithContractRelease(r ContractRelease) (Plan, error) {
	if r.Ticket == "" || r.Writer == "" || r.Ticket == r.Writer {
		return p, errors.New("a contract wait is released for two tickets: the one that waits and the writer")
	}
	if r.Why = strings.TrimSpace(r.Why); r.Why == "" {
		return p, errors.New("say why the contract wait is released")
	}
	if p.usesContractOf(r.Ticket, r.Writer) == "" {
		return p, fmt.Errorf("the plan has no contract wait of %s on %s: %s uses no contract %s writes; afm plan --show lists its contracts",
			r.Ticket, r.Writer, r.Ticket, r.Writer)
	}
	p.ContractReleases = slices.DeleteFunc(slices.Clone(p.ContractReleases), func(x ContractRelease) bool {
		return x.Ticket == r.Ticket && x.Writer == r.Writer
	})
	p.ContractReleases = append(p.ContractReleases, r)
	return p, nil
}

// ContractReleased reports whether an operator released ticket's wait on
// the contracts writer writes.
func (p Plan) ContractReleased(ticket, writer string) bool {
	return slices.ContainsFunc(p.ContractReleases, func(r ContractRelease) bool { return r.Ticket == ticket && r.Writer == writer })
}

// ContractReleasesText is the plan's contract releases as afm plan --show
// and afm status list them; a plan with none says nothing.
func ContractReleasesText(p Plan) string {
	if len(p.ContractReleases) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nContract waits released:\n")
	for _, r := range p.ContractReleases {
		by := "released by the operator"
		if r.By != "" {
			by += " " + r.By
		}
		fmt.Fprintf(&b, "  %s does not wait on %s's %s contract (%s: %s)\n", r.Ticket, r.Writer, p.usesContractOf(r.Ticket, r.Writer), by, r.Why)
	}
	return b.String()
}

// WritesSurface reports whether key produces the surface the plan graph
// names surface: it adds to that surface itself, not only uses its
// contract.
func (p Plan) WritesSurface(key, surface string) bool {
	e, ok := p.Ticket(key)
	return ok && producesSurface(p, e, surface)
}

func producesSurface(p Plan, e Entry, surface string) bool {
	return slices.ContainsFunc(e.Produces, func(s string) bool { return p.SurfaceOf(e.Ticket, s) == surface })
}

// usesContractOf is a surface key consumes whose contract other produces,
// as the plan graph names it, whether or not the wait was released; ""
// when ContractWaits has key wait on none of other's, or when either is
// not planned.
func (p Plan) usesContractOf(key, other string) string {
	for _, w := range p.contractWaits(key, true) {
		if w.Producer == other {
			return w.Surface
		}
	}
	return ""
}
