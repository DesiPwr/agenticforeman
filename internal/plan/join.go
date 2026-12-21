package plan

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// Join places t, a ticket that joins pl's run after pl was approved, in pl
// as Plan places any ticket: in one of the run's repos, classified against
// pl's surfaces and the tickets already planned, with the build order
// derived again. t.JoinedAfter names the tickets whose pull request is open
// as it joins; it goes after those pl plans. One the architect
// cannot place or classify is held in pl
// for a person. The plan is recorded and returned; what pl was approved with
// is kept. A ticket pl already plans or holds is refused.
func (p *Planner) Join(ctx context.Context, pl Plan, t Ticket) (Plan, error) {
	_, planned := pl.Ticket(t.Key)
	_, held := pl.Held(t.Key)
	if planned || held {
		return Plan{}, fmt.Errorf("join %s: the plan already has it", t.Key)
	}
	// A joining ticket is placed in one repo; a split is offered at planning.
	placed, unplaced, _, err := p.place(ctx, []Ticket{t}, false)
	if err != nil {
		return Plan{}, fmt.Errorf("join %s: %w", t.Key, err)
	}
	if len(unplaced) > 0 {
		return p.joinHeld(ctx, pl, unplaced[0])
	}
	t = placed[0]
	others := make([]Ticket, 0, len(pl.Tickets)+1)
	for _, e := range pl.Tickets {
		others = append(others, e.Ticket)
	}
	c, err := p.classify(ctx, pl.Surfaces, append(slices.Clone(others), t), t)
	if errors.Is(err, ErrNeedsPerson) {
		return p.joinHeld(ctx, pl, HeldTicket{Key: t.Key, Reason: "the architect could not classify it, so a person was asked"})
	}
	if err != nil {
		return Plan{}, fmt.Errorf("join %s: %w", t.Key, err)
	}
	c.JoinedAfter = slices.DeleteFunc(slices.Clone(t.JoinedAfter), func(k string) bool { return !pl.Planned(k) })
	// Numbered, so the tickets planned before it wait on none of its
	// contracts: their plan never gave them it.
	c.Joined = nextJoin(pl)
	tickets := append(others, c)
	frozen, err := p.frozen(ctx, pl.Surfaces, tickets)
	if err != nil {
		return Plan{}, err
	}
	out := Derive(pl.Surfaces, tickets, frozen)
	keepApproved(&out, pl)
	out.HeldTickets = pl.HeldTickets
	if err := p.nameMoved(ctx, &out, c.Repo); err != nil {
		return Plan{}, err
	}
	if err := p.record(ctx, out); err != nil {
		return Plan{}, err
	}
	return out, nil
}

// joinHeld records pl with h held for a person.
func (p *Planner) joinHeld(ctx context.Context, pl Plan, h HeldTicket) (Plan, error) {
	out := pl
	out.HeldTickets = append(slices.Clone(pl.HeldTickets), h)
	if err := p.record(ctx, out); err != nil {
		return Plan{}, err
	}
	return out, nil
}

// keepApproved carries what pl was approved with onto out, a plan derived
// again from pl's surfaces: where its surfaces came from, the tickets
// picked, its naming, repos and bases, and whether it takes its epic.
func keepApproved(out *Plan, pl Plan) {
	out.SurfacesFrom, out.SurfaceMap, out.SurfaceMaps = pl.SurfacesFrom, pl.SurfaceMap, pl.SurfaceMaps
	out.Picked, out.LeftOut, out.TakesEpic = pl.Picked, pl.LeftOut, pl.TakesEpic
	out.Naming, out.RepoNaming = pl.Naming, pl.RepoNaming
	out.Base, out.RepoBases, out.Repos = pl.Base, pl.RepoBases, pl.Repos
	out.Splits, out.LocalOnlyProject = pl.Splits, pl.LocalOnlyProject
	// The tracker links the run wrote for its order, and those earlier
	// runs wrote for contract waits, so a join neither writes them again
	// nor has the scheduler read afm's contract links as blockers.
	out.OrderLinks, out.OrderDisagrees, out.OrderLinked = pl.OrderLinks, pl.OrderDisagrees, pl.OrderLinked
	out.EarlierContractLinks = pl.EarlierContractLinks
}
