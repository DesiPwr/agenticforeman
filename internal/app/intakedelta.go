package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// intakeDelta keeps a new version of a document compared with the kept
// version r names: unchanged clauses keep their ledger entries, the changed,
// added and removed ones there may be something to build for are drafted
// into proposals, and a report says what afm recommends for each. Nothing in
// the tracker is moved, edited or created: a person decides first.
func (b *backend) intakeDelta(ctx context.Context, r api.IntakeRequest, sd store.IntakeDoc, upd []intake.Clause,
	clauses []store.IntakeClause) (api.IntakeDoc, error) {
	from, err := b.st.IntakeByVersion(ctx, r.Name, intake.Version(r.DeltaFrom))
	if err != nil {
		return api.IntakeDoc{}, apiErr(err)
	}
	old, footnotes, err := b.partKept(ctx, from.ID)
	if err != nil {
		return api.IntakeDoc{}, err
	}
	carriers, err := b.carriers(ctx, from.ID)
	if err != nil {
		return api.IntakeDoc{}, err
	}
	delta := intake.Diff(old, upd)
	rest, settled := intake.Settle(r.Name, from.Version, sd.Version, delta, carriers)
	keep := settled.Keep
	for _, p := range delta.Unchanged {
		keep[intake.ClauseID(r.Name, from.Version, p.Old)] = intake.ClauseID(r.Name, sd.Version, p.New)
	}
	var carry []store.LedgerEntry
	for _, c := range settled.Carry {
		carry = append(carry, store.LedgerEntry{Clause: c.Clause, Ticket: c.Ticket, State: store.LedgerCarried})
	}
	var proposals []store.IntakeProposal
	for _, p := range intake.Draft(r.Name, from.Version, sd.Version, rest, carriers) {
		proposals = append(proposals, store.IntakeProposal{Kind: p.Kind, Ticket: p.Ticket,
			OldClause: p.OldClause, NewClause: p.NewClause, OldText: p.OldText, NewText: p.NewText})
	}
	// The footnotes are left out of the delta, so nothing would ever move
	// their tickets on: they would stay stale with nothing to approve.
	var drop []string
	for _, c := range footnotes {
		drop = append(drop, intake.ClauseID(r.Name, from.Version, c))
	}
	report := b.deltaReport(ctx, r.Name, from.Version, sd.Version, delta, settled, carriers)
	d, err := b.st.CreateIntakeDelta(ctx, sd, clauses,
		store.IntakeDelta{From: from.ID, Keep: keep, Carry: carry, Drop: drop, Proposals: proposals})
	if err != nil {
		return api.IntakeDoc{}, intakeErr(err)
	}
	if err := b.saveReport(ctx, d.ID, report); err != nil {
		return api.IntakeDoc{}, err
	}
	kept, err := b.st.IntakeProposals(ctx, d.ID)
	if err != nil {
		return api.IntakeDoc{}, err //nolint:wrapcheck // the store says what it was doing
	}
	out := toIntakeDoc(d)
	out.Delta = deltaAnswer(r.Name, from.Version, sd.Version, delta, kept)
	out.Delta.Report = report
	return out, nil
}

// IntakeDelta is what the delta that kept intake id found, compared again
// from the two versions' kept clauses, with its proposals as they stand and
// its report as it was taken in. An intake taken in whole, or unknown, wraps
// ErrNotFound.
func (b *backend) IntakeDelta(ctx context.Context, id int64) (api.IntakeDelta, error) {
	d, err := b.st.GetIntake(ctx, id)
	if err != nil {
		return api.IntakeDelta{}, apiErr(err)
	}
	if d.DeltaFrom == "" {
		return api.IntakeDelta{}, fmt.Errorf("%w: %s v%s was taken in whole, not as a delta", api.ErrNotFound, d.Name, d.Version)
	}
	from, err := b.st.IntakeByVersion(ctx, d.Name, d.DeltaFrom)
	if err != nil {
		return api.IntakeDelta{}, apiErr(err)
	}
	old, err := b.keptClauses(ctx, from.ID)
	if err != nil {
		return api.IntakeDelta{}, err
	}
	upd, err := b.keptClauses(ctx, d.ID)
	if err != nil {
		return api.IntakeDelta{}, err
	}
	ps, err := b.st.IntakeProposals(ctx, d.ID)
	if err != nil {
		return api.IntakeDelta{}, apiErr(err)
	}
	out := deltaAnswer(d.Name, from.Version, d.Version, intake.Diff(old, upd), ps)
	if out.Report, _, err = b.versionRecord(ctx, id); err != nil {
		return api.IntakeDelta{}, err
	}
	return *out, nil
}

// keptClauses are a kept document's clauses as intake reads them, without
// the footnotes an earlier read kept among them.
func (b *backend) keptClauses(ctx context.Context, id int64) ([]intake.Clause, error) {
	requirements, _, err := b.partKept(ctx, id)
	return requirements, err
}

// partKept parts a kept document's clauses into requirements and footnotes,
// reading its text again to tell which is which.
func (b *backend) partKept(ctx context.Context, id int64) (requirements, footnotes []intake.Clause, err error) {
	d, err := b.st.GetIntake(ctx, id)
	if err != nil {
		return nil, nil, apiErr(err)
	}
	reader, err := intake.ReaderFor(d.Format)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s v%s again: %w", d.Name, d.Version, err)
	}
	again, err := reader.Read([]byte(d.Text))
	if err != nil {
		return nil, nil, fmt.Errorf("read %s v%s again: %w", d.Name, d.Version, err)
	}
	stored, err := b.st.IntakeClauses(ctx, id)
	if err != nil {
		return nil, nil, apiErr(err)
	}
	kept := make([]intake.Clause, len(stored))
	for i, c := range stored {
		kept[i] = intake.Clause{Requirement: c.Requirement, Sentence: c.Sentence, Label: c.Label, Text: c.Text}
	}
	requirements, footnotes = intake.PartFootnotes(kept, again)
	return requirements, footnotes, nil
}

// carriers are the tickets carrying each clause of an intake, by clause id.
func (b *backend) carriers(ctx context.Context, id int64) (map[string][]string, error) {
	ledger, err := b.st.IntakeLedger(ctx, id)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	out := map[string][]string{}
	for _, e := range ledger {
		if e.State == store.LedgerCarried {
			out[e.Clause] = append(out[e.Clause], e.Ticket)
		}
	}
	return out, nil
}

func deltaAnswer(name, from, to string, d intake.Delta, ps []store.IntakeProposal) *api.IntakeDelta {
	clause := func(version string, c intake.Clause) api.Clause {
		return api.Clause{ID: intake.ClauseID(name, version, c), Requirement: c.Requirement, Sentence: c.Sentence, Label: c.Label, Text: c.Text}
	}
	out := &api.IntakeDelta{From: from, Unchanged: len(d.Unchanged), Changed: []api.ClauseChange{}, Added: []api.Clause{}, Removed: []api.Clause{},
		Proposals: make([]api.Proposal, len(ps)), Report: []api.ClauseReport{}}
	for _, p := range d.Changed {
		out.Changed = append(out.Changed, api.ClauseChange{Old: clause(from, p.Old), New: clause(to, p.New)})
	}
	for _, c := range d.Added {
		out.Added = append(out.Added, clause(to, c))
	}
	for _, c := range d.Removed {
		out.Removed = append(out.Removed, clause(from, c))
	}
	for i, p := range ps {
		out.Proposals[i] = toProposal(p)
	}
	return out
}

func toProposal(p store.IntakeProposal) api.Proposal {
	return api.Proposal{ID: p.ID, Intake: p.DocID, Kind: p.Kind, Ticket: p.Ticket, OldClause: p.OldClause, NewClause: p.NewClause,
		OldText: p.OldText, NewText: p.NewText, State: p.State, Reason: p.Reason, DecidedBy: p.DecidedBy, Decided: p.DecidedAt}
}

// changeNote tells a builder which clauses changed under its ticket and how.
func changeNote(d store.IntakeDoc, ps []store.IntakeProposal) string {
	parts := []string{fmt.Sprintf("Requirements this ticket carries changed in %s v%s; it was built on v%s.", d.Name, d.Version, d.DeltaFrom)}
	for _, p := range ps {
		parts = append(parts, clauseChange(p))
	}
	return strings.Join(parts, "\n\n")
}

// clauseChange is one proposal's clause, its old wording and its new.
func clauseChange(p store.IntakeProposal) string {
	if p.Kind == intake.ProposeRemove {
		return fmt.Sprintf("%s was removed.\nWas: %s", p.OldClause, p.OldText)
	}
	return fmt.Sprintf("%s is now %s.\nWas: %s\nNow: %s", p.OldClause, p.NewClause, p.OldText, p.NewText)
}

// SetLedger records what carries a clause.
func (b *backend) SetLedger(ctx context.Context, e api.LedgerEntry) error {
	e.Clause, e.Ticket, e.State = strings.TrimSpace(e.Clause), strings.TrimSpace(e.Ticket), strings.TrimSpace(e.State)
	if e.Remove {
		if e.State != store.LedgerCarried || e.Ticket == "" {
			return fmt.Errorf("%w: only a carrying ticket can be removed from a clause", api.ErrInvalid)
		}
		return intakeErr(b.st.RemoveCarrier(ctx, e.Clause, e.Ticket))
	}
	return intakeErr(b.st.SetLedger(ctx, store.LedgerEntry{Clause: e.Clause, Ticket: e.Ticket, State: e.State, Reason: e.Reason}))
}

// IntakeProposals lists a delta's proposals in the order drafted.
func (b *backend) IntakeProposals(ctx context.Context, id int64) ([]api.Proposal, error) {
	ps, err := b.st.IntakeProposals(ctx, id)
	if err != nil {
		return nil, apiErr(err)
	}
	out := make([]api.Proposal, len(ps))
	for i, p := range ps {
		out[i] = toProposal(p)
	}
	return out, nil
}

// staleHeld are the tickets carrying a clause not at its document's latest
// version, each with why, and the rest: planning them now would build on
// old wording.
func staleHeld(ctx context.Context, st *store.Store, keys []string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keys {
		stale, err := st.StaleClauses(ctx, k)
		if err != nil {
			return nil, err //nolint:wrapcheck // the store says what it was doing
		}
		if len(stale) == 0 {
			continue
		}
		var parts []string
		for _, s := range stale {
			parts = append(parts, fmt.Sprintf("%s (%s is at v%s)", s.Clause, s.Doc, s.Latest))
		}
		out[k] = "carries requirement clauses not at their document's latest version: " + strings.Join(parts, ", ") +
			"; approve the delta's proposals for it first (afm intake proposals <id>)"
	}
	return out, nil
}
