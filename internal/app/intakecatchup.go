package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// caughtUp is where catching a ticket's clause up ended: the clause it now
// carries, and the proposal for the change after it, 0 when none waits.
type caughtUp struct {
	clause string
	next   int64
}

// bringUp is catchUp for an approval that stands already: a failure leaves
// the ticket on clause and is returned as a problem for a person.
func (b *backend) bringUp(ctx context.Context, ticket, clause string) (caughtUp, string) {
	at, err := b.catchUp(ctx, ticket, clause)
	if err != nil {
		return caughtUp{clause: clause}, fmt.Sprintf("%s still carries %s, not a later version: %v", ticket, clause, err)
	}
	return at, ""
}

// catchUp follows a clause ticket has just come to carry through the
// versions kept since its own. While its statement holds the ticket moves
// along with it; at the first change or removal that is proposed for the
// ticket, and its approval carries on from there. Those later versions were
// taken in while the ticket still carried an older clause, so none of them
// could have asked this of it. For the same reason one may have been taken
// in whole, so every kept version is followed, not only the deltas.
func (b *backend) catchUp(ctx context.Context, ticket, clause string) (caughtUp, error) {
	at := caughtUp{clause: clause}
	var next *store.IntakeProposal
	d, err := b.st.ClauseIntake(ctx, clause)
	if err != nil {
		return at, err //nolint:wrapcheck // the store says what it was doing
	}
	if gone, err := b.dropOldFootnote(ctx, ticket, clause, d); gone || err != nil {
		return at, err
	}
	for {
		later, err := b.st.VersionAfter(ctx, d)
		if errors.Is(err, store.ErrNotFound) {
			break
		}
		if err != nil {
			return at, err //nolint:wrapcheck // the store says what it was doing
		}
		held, change, err := b.step(ctx, ticket, at.clause, d, later)
		if err != nil {
			return at, fmt.Errorf("follow %s into v%s: %w", at.clause, later.Version, err)
		}
		if held == "" {
			next = change
			break
		}
		at.clause, d = held, later
	}
	id, err := b.st.CatchUpCarrier(ctx, ticket, clause, at.clause, next)
	if err != nil {
		return caughtUp{clause: clause}, err //nolint:wrapcheck // the store says what it was doing
	}
	at.next = id
	return at, nil
}

// dropOldFootnote takes ticket off a footnote an earlier read kept in the
// version d, once a later version is kept: no later one has a clause to move
// it to. It says whether it did.
func (b *backend) dropOldFootnote(ctx context.Context, ticket, clause string, d store.IntakeDoc) (bool, error) {
	_, err := b.st.VersionAfter(ctx, d)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err //nolint:wrapcheck // the store says what it was doing
	}
	kept, err := b.keptClauses(ctx, d.ID)
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(kept, func(c intake.Clause) bool {
		return intake.Footnote(c) && intake.ClauseID(d.Name, d.Version, c) == clause
	}) {
		return false, nil
	}
	if err := b.st.RemoveCarrier(ctx, clause, ticket); err != nil {
		return false, err //nolint:wrapcheck // the store says what it was doing
	}
	return true, nil
}

// step is what the version later did to clause, of the version from, that
// ticket carries: the clause of later still saying it, or else the change to
// propose. Both are empty when there is nothing to move or to ask.
func (b *backend) step(ctx context.Context, ticket, clause string, from, later store.IntakeDoc) (string, *store.IntakeProposal, error) {
	old, err := b.keptClauses(ctx, from.ID)
	if err != nil {
		return "", nil, err
	}
	upd, err := b.keptClauses(ctx, later.ID)
	if err != nil {
		return "", nil, err
	}
	delta := intake.Diff(old, upd)
	for _, p := range delta.Unchanged {
		if intake.ClauseID(from.Name, from.Version, p.Old) == clause {
			return intake.ClauseID(from.Name, later.Version, p.New), nil, nil
		}
	}
	carriers := map[string][]string{clause: {ticket}}
	rest, settled := intake.Settle(from.Name, from.Version, later.Version, delta, carriers)
	if kept, ok := settled.Keep[clause]; ok {
		return kept, nil, nil
	}
	ps := intake.Draft(from.Name, from.Version, later.Version, rest, carriers)
	i := slices.IndexFunc(ps, func(p intake.Proposal) bool { return p.Ticket == ticket && p.OldClause == clause })
	if i < 0 {
		return "", nil, nil
	}
	p := ps[i]
	return "", &store.IntakeProposal{DocID: later.ID, Kind: p.Kind, Ticket: ticket,
		OldClause: p.OldClause, NewClause: p.NewClause, OldText: p.OldText, NewText: p.NewText}, nil
}
