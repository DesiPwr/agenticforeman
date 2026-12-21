package plan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// DefaultFoundationChain is how long a plan's longest chain may grow before
// the architect looks for shared new design to split out, unless
// the pack's [plan] foundation_chain says otherwise.
const DefaultFoundationChain = 3

// FoundationPlaceholder is the foundation's key in a proposal's builds-on
// line and its shape with the split, until the foundation is filed.
const FoundationPlaceholder = "{foundation}"

// What the operator did with a proposed foundation.
const (
	FoundationAccepted = "accepted"
	FoundationDeclined = "declined"
)

// Events recording what became of a proposed foundation. EventFoundationSplit
// is on each ticket of the split, the foundation included, and its body the
// proposal as accepted; EventFoundationDeclined is on each ticket the
// proposal covered, and its body the proposal declined, so a later plan of
// the same tickets does not offer it again.
const (
	EventFoundationSplit    = "foundation_split"
	EventFoundationDeclined = "foundation_declined"
)

// FoundationProposal is the architect's proposal, before approval, to split
// a foundation ticket out of a plan whose chain comes from shared new
// design: the foundation lands the shared pieces as fixed
// contracts, and each of Tickets builds on it and only adds, so they build
// at once instead of one after another.
type FoundationProposal struct {
	Title    string   `json:"title"`
	Criteria []string `json:"criteria"`
	// BuildsOn is the line each of Tickets gains, FoundationPlaceholder
	// where the foundation's key goes (see BuildsOnLine).
	BuildsOn string `json:"builds_on"`
	Reason   string `json:"reason"`
	// Tickets are the tickets that would build on it, sorted; Surfaces the
	// design surfaces, as their producers name them, it would produce in
	// their place, in Repo (empty in a plan of one repo).
	Tickets  []string `json:"tickets"`
	Surfaces []string `json:"surfaces"`
	Repo     string   `json:"repo,omitempty"`
	Project  string   `json:"project,omitempty"`
	// Team and Status are where the foundation is filed with the split: the
	// run's tracker team and ready status, as the plan was made with.
	Team   string `json:"team,omitempty"`
	Status string `json:"status,omitempty"`
	// Planned and WithSplit are the plan's shape as planned and with the
	// foundation: its longest chain and expected peak of builders.
	Planned   Parallelism `json:"planned"`
	WithSplit Parallelism `json:"with_split"`
	// Decision is FoundationAccepted or FoundationDeclined once the plan was
	// approved, empty while proposed; Key is the foundation's ticket once
	// filed.
	Decision string `json:"decision,omitempty"`
	Key      string `json:"key,omitempty"`
}

// BuildsOnLine is the builds-on line naming the foundation as key.
func (f FoundationProposal) BuildsOnLine(key string) string {
	if strings.Contains(f.BuildsOn, FoundationPlaceholder) {
		return strings.ReplaceAll(f.BuildsOn, FoundationPlaceholder, key)
	}
	return fmt.Sprintf("%s (foundation: %s)", f.BuildsOn, key)
}

// PlannedText is the plan's shape as planned, in plain words.
func (f FoundationProposal) PlannedText() string {
	return fmt.Sprintf("%d in a row, %d %s at a time", len(f.Planned.Chain), f.Planned.Peak, plural(f.Planned.Peak, "builder", "builders"))
}

// WithSplitText is the plan's shape with the foundation, in plain words.
// The chain past the foundation is named only when something besides the
// foundation still chains.
func (f FoundationProposal) WithSplitText() string {
	text := fmt.Sprintf("foundation first, then %d at once", f.WithSplit.Peak)
	if n := len(f.WithSplit.Chain); n > 2 {
		text += fmt.Sprintf(", %d in a row at most", n)
	}
	return text
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// FoundationText is the plan's foundation proposal, or why its chain
// stands, as afm plan --show prints it.
func FoundationText(p Plan) string {
	f := p.Foundation
	if f == nil {
		if p.ChainStands == "" {
			return ""
		}
		return "\nIts chain stands: " + p.ChainStands + "\n"
	}
	var b strings.Builder
	switch f.Decision {
	case FoundationAccepted:
		fmt.Fprintf(&b, "\nFoundation %s, split out at approval: %s\n", f.Key, f.Title)
	case FoundationDeclined:
		fmt.Fprintf(&b, "\nFoundation declined at approval: %s\n", f.Title)
	default:
		fmt.Fprintf(&b, "\nProposed foundation: %s\n", f.Title)
	}
	fmt.Fprintf(&b, "  Why: %s\n  As planned: %s.\n  With the foundation: %s.\n  Its criteria:\n", f.Reason, f.PlannedText(), f.WithSplitText())
	for _, c := range f.Criteria {
		fmt.Fprintf(&b, "    * %s\n", c)
	}
	fmt.Fprintf(&b, "  Each of %s gains: %s\n", strings.Join(f.Tickets, ", "), f.BuildsOnLine(cmpOr(f.Key, "the foundation")))
	if f.Decision == "" {
		b.WriteString("  Approve with it: afm plan --approve --with-split; as planned: afm plan --approve --without-split\n")
	}
	return b.String()
}

// chainLink is one hold in a plan's longest chain: to starts after from,
// because of cause ("blocker", "contract" or "conflict"), on surface when
// a conflict set.
type chainLink struct {
	from, to, cause string
	set             ConflictSet
}

// chainLinks are the holds along chain, first first.
func (p Plan) chainLinks(chain []string) []chainLink {
	var out []chainLink
	for i := 1; i < len(chain); i++ {
		from, to := chain[i-1], chain[i]
		l := chainLink{from: from, to: to}
		switch {
		case slices.Contains(p.WaitsFor(to), from):
			l.cause = "blocker"
		case p.ContractOf(to, from) != "":
			l.cause = "contract"
		default:
			l.cause = "conflict"
			shown, _ := p.Shared(to, from)
			if i := slices.IndexFunc(p.ConflictSets, func(cs ConflictSet) bool { return cs.Shown() == shown }); i >= 0 {
				l.set = p.ConflictSets[i]
			}
		}
		out = append(out, l)
	}
	return out
}

// chainStandsText says why a chain of only stated holds stands.
func chainStandsText(links []chainLink) string {
	parts := make([]string, len(links))
	for i, l := range links {
		if l.cause == "blocker" {
			parts[i] = l.from + " blocks " + l.to
		} else {
			parts[i] = l.to + " uses " + l.from + "'s contract"
		}
	}
	return "its chain comes from blockers and contracts the tickets already state (" + strings.Join(parts, "; ") +
		"), not from shared new design, so no foundation would shorten it"
}

// foundationCandidate is the proposal p would get, before the architect
// words it: the design surfaces the chain's conflict sets hold, and the
// tickets producing them. It is nil with why when p gets none.
func (p Plan) foundationCandidate(builders, limit int) (*FoundationProposal, string) {
	par := p.Parallelism(builders)
	long := len(par.Chain) >= limit || (builders > 0 && par.Peak*2 < builders)
	if len(p.Order) < 2 || len(par.Chain) < 2 || !long {
		return nil, ""
	}
	links := p.chainLinks(par.Chain)
	f := &FoundationProposal{Planned: par}
	f.Repo, f.Surfaces, f.Tickets = designShared(links)
	if len(f.Surfaces) == 0 {
		return nil, chainStandsText(links)
	}
	slices.SortFunc(f.Tickets, compareKeys)
	if e, ok := p.Ticket(f.Tickets[0]); ok {
		f.Project = e.Project
	}
	f.WithSplit = WithFoundation(p, *f, FoundationPlaceholder).Parallelism(builders)
	if f.WithSplit.Peak <= par.Peak && len(f.WithSplit.Chain) >= len(par.Chain) {
		return nil, "its chain comes from shared design on " + strings.Join(f.Surfaces, ", ") + ", but a foundation would not shorten it"
	}
	return f, ""
}

// designShared are the design surfaces the chain's conflict sets hold, in
// the repo of the first, and every ticket of those sets: what a
// foundation would produce, and who would build on it.
func designShared(links []chainLink) (repo string, surfaces, tickets []string) {
	for _, l := range links {
		if l.cause != "conflict" || l.set.Surface == "" || (surfaces != nil && l.set.Repo != repo) {
			continue
		}
		repo = l.set.Repo
		if !slices.Contains(surfaces, l.set.Surface) {
			surfaces = append(surfaces, l.set.Surface)
		}
		for _, k := range l.set.Tickets {
			if !slices.Contains(tickets, k) {
				tickets = append(tickets, k)
			}
		}
	}
	return repo, surfaces, tickets
}

// declined reports whether the operator declined a foundation for exactly
// these tickets before.
func declined(sets [][]string, tickets []string) bool {
	return slices.ContainsFunc(sets, func(s []string) bool {
		return slices.Equal(slices.Sorted(slices.Values(s)), slices.Sorted(slices.Values(tickets)))
	})
}

// WithFoundation is p with f's foundation planned as key: it produces f's
// surfaces, and each of f's tickets consumes them instead, so they wait for
// its contract and then build at once. The rest of the plan is kept as it
// was, contracts already frozen included.
func WithFoundation(p Plan, f FoundationProposal, key string) Plan {
	frozen := frozenOf(p)
	tickets := make([]Ticket, 0, len(p.Tickets)+1)
	for _, e := range p.Tickets {
		t := e.Ticket
		if slices.Contains(f.Tickets, t.Key) {
			t.Produces = slices.DeleteFunc(slices.Clone(t.Produces), func(s string) bool { return slices.Contains(f.Surfaces, s) })
			t.Guessed = slices.DeleteFunc(slices.Clone(t.Guessed), func(s string) bool { return slices.Contains(f.Surfaces, s) })
			t.Consumes = slices.Clone(t.Consumes)
			for _, s := range f.Surfaces {
				if !slices.Contains(t.Consumes, s) {
					t.Consumes = append(t.Consumes, s)
				}
			}
		}
		tickets = append(tickets, t)
	}
	tickets = append(tickets, Ticket{Key: key, Title: f.Title, Project: f.Project, Repo: f.Repo, Size: SizeM,
		Produces: slices.Clone(f.Surfaces), RepoWhy: "the foundation split out of " + strings.Join(f.Tickets, ", ") + " at approval"})
	d := Derive(p.Surfaces, tickets, frozen)
	q := p
	q.Tickets, q.ConflictSets, q.Overlaps, q.OverlapsClassed, q.Order = d.Tickets, d.ConflictSets, d.Overlaps, d.OverlapsClassed, d.Order
	if len(q.Picked) > 0 && !slices.Contains(q.Picked, key) {
		q.Picked = append(slices.Clone(q.Picked), key)
	}
	nameTickets(&q)
	accepted := f
	accepted.Key, accepted.Decision = key, FoundationAccepted
	q.Foundation, q.ChainStands = &accepted, ""
	return q
}

// frozenOf are the surfaces whose contract p found frozen when it was
// made, as Derive's frozen map: those a consumer neither waits for nor
// builds from the base.
func frozenOf(p Plan) map[string]bool {
	out := map[string]bool{}
	for _, e := range p.Tickets {
		for _, s := range e.Consumes {
			k := p.SurfaceOf(e.Ticket, s)
			if !slices.Contains(e.WaitsForContracts, k) && !slices.Contains(e.BuildsOnBase, k) {
				out[k] = true
			}
		}
	}
	return out
}

// AddCriterion is desc with line added as the last of its acceptance
// criteria, or under a new criteria heading when it has none.
func AddCriterion(desc, line string) string {
	lines := strings.Split(strings.TrimRight(desc, "\n"), "\n")
	head := slices.IndexFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, "#") && strings.EqualFold(strings.TrimSpace(strings.TrimLeft(l, "#")), "acceptance criteria")
	})
	if head < 0 {
		return strings.TrimRight(desc, "\n") + "\n\n## Acceptance criteria\n\n* " + line + "\n"
	}
	end := len(lines)
	for i := head + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "#") {
			end = i
			break
		}
	}
	last := head
	for i := head + 1; i < end; i++ {
		if strings.TrimSpace(lines[i]) != "" {
			last = i
		}
	}
	out := slices.Concat(lines[:last+1], []string{"* " + line}, lines[last+1:])
	return strings.Join(out, "\n") + "\n"
}

type foundationReply struct {
	Title    string   `json:"title"`
	Criteria []string `json:"criteria"`
	BuildsOn string   `json:"builds_on"`
	Reason   string   `json:"reason"`
}

// checkFoundation refuses a proposal the planner cannot show: no one-line
// title, no criteria or a blank one, no builds-on line, or no reason.
func checkFoundation(r foundationReply) error {
	switch {
	case strings.TrimSpace(r.Title) == "" || strings.ContainsAny(r.Title, "\r\n"):
		return errors.New("the title must be one non-blank line")
	case len(r.Criteria) == 0 || slices.ContainsFunc(r.Criteria, func(c string) bool { return strings.TrimSpace(c) == "" }):
		return errors.New("give the foundation's acceptance criteria, none blank")
	case strings.TrimSpace(r.BuildsOn) == "" || strings.ContainsAny(r.BuildsOn, "\r\n"):
		return errors.New("builds_on must be one non-blank line")
	case strings.TrimSpace(r.Reason) == "":
		return errors.New("the reply gives no reason")
	}
	return nil
}

const foundationQuestion = "Which foundation ticket would let these tickets build at once?"

// proposeFoundation asks the architect to word the foundation for f's
// tickets, of tickets. A reply it cannot use twice leaves no proposal and
// asks no person: the plan is good without one.
func (a *Architect) proposeFoundation(ctx context.Context, f FoundationProposal, tickets []Ticket) (foundationReply, error) {
	var list strings.Builder
	for _, t := range tickets {
		if slices.Contains(f.Tickets, t.Key) {
			fmt.Fprintf(&list, "### %s: %s\n%s\n\n", t.Key, t.Title, t.Description)
		}
	}
	body := fmt.Sprintf("%s\n\nThese tickets each change the same shared design (%s), so they would build one after another: "+
		"%d in a row, %d at a time. Propose one foundation ticket, built first, that lands the shared pieces as fixed "+
		"contracts: types, stored records, messages, empty routes and commands, test helpers, with the tests to write. "+
		"Each ticket below then builds on the foundation and only adds, so they build at once.\n"+
		"Give the foundation's title, its acceptance criteria (the shared pieces and the tests to write, one per line), "+
		"and builds_on: the one line each other ticket gains saying it builds on the foundation and only adds, with %s "+
		"where the foundation's key goes.\n\nTickets:\n\n%s",
		foundationQuestion, strings.Join(f.Surfaces, ", "), len(f.Planned.Chain), f.Planned.Peak, FoundationPlaceholder, list.String())
	var got foundationReply
	_, err := a.ask(ctx, ask{
		kind:     store.DecisionPlan,
		question: foundationQuestion,
		body:     body,
		format:   `{"title": "...", "criteria": ["..."], "builds_on": "Builds on {foundation} ... and only adds.", "reason": "<one or two sentences>"}`,
		tickets:  f.Tickets,
		quiet:    true,
		check: func(text string) (string, string, error) {
			var r foundationReply
			if err := decodeStrict(text, &r); err != nil {
				return "", "", err
			}
			if err := checkFoundation(r); err != nil {
				return "", "", err
			}
			got = r
			return "foundation: " + r.Title, r.Reason, nil
		},
	})
	return got, err
}

// foundation proposes a foundation for pl when its chain comes from shared
// new design, or says why its chain stands. tickets are those
// planned, with their descriptions.
func (p *Planner) foundation(ctx context.Context, pl *Plan, tickets []Ticket) error {
	limit := p.cfg.FoundationChain
	if limit <= 0 {
		limit = DefaultFoundationChain
	}
	f, why := pl.foundationCandidate(p.cfg.Builders, limit)
	switch {
	case f == nil:
		pl.ChainStands = why
		return nil
	case declined(p.cfg.DeclinedFoundations, f.Tickets):
		pl.ChainStands = "a foundation for " + strings.Join(f.Tickets, ", ") + " was declined before, so it is not proposed again"
		return nil
	}
	r, err := p.arch.proposeFoundation(ctx, *f, tickets)
	switch {
	case errors.Is(err, ErrNeedsPerson):
		pl.ChainStands = "its chain comes from shared design on " + strings.Join(f.Surfaces, ", ") +
			", but the architect could not propose a foundation for it"
		return nil
	case err != nil:
		return err
	}
	f.Title, f.Criteria, f.BuildsOn, f.Reason = r.Title, r.Criteria, r.BuildsOn, r.Reason
	f.Team, f.Status = p.cfg.Team, p.cfg.ReadyState
	pl.Foundation = f
	return nil
}

// Description is the foundation's ticket as filed: where it came from,
// and its criteria last, so nothing after them reads as one.
func (f FoundationProposal) Description() string {
	return fmt.Sprintf("Split out at approval as the foundation of %s: %s\n\n"+
		"It lands the shared pieces they all need as fixed contracts, so each of them builds on it and only adds.\n\n"+
		"## Acceptance criteria\n\n* %s\n", strings.Join(f.Tickets, ", "), f.Reason, strings.Join(f.Criteria, "\n* "))
}

// surfaceRelinker is what moving tickets' surface edges needs of the store.
type surfaceRelinker interface {
	recorder
	UnlinkTicketSurfaces(ctx context.Context, runID int64, ticket string) error
}

// RelinkTickets stores pl's edges again for the tickets keys, dropping
// those they had, as when a foundation took over the surfaces they
// produced. The plan itself is saved by the caller.
func RelinkTickets(ctx context.Context, g surfaceRelinker, runID int64, pl Plan, keys []string) error {
	for _, k := range keys {
		if err := g.UnlinkTicketSurfaces(ctx, runID, k); err != nil {
			return fmt.Errorf("plan: %w", err)
		}
		if e, ok := pl.Ticket(k); ok {
			if err := link(ctx, g, runID, pl.Surfaces, e); err != nil {
				return err
			}
		}
	}
	return nil
}
