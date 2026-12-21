package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventRequirementChanged is written to the run a ticket was built in when
// a delta sends it back because a clause it carries changed. Its body is a
// requirementChanged.
const EventRequirementChanged = "requirement_changed"

type requirementChanged struct {
	By      string   `json:"by"`
	Doc     string   `json:"doc"`
	Version string   `json:"version"`
	Clauses []string `json:"clauses"`
}

// intakeDelta keeps a new version of a document compared with the kept
// version r names: unchanged clauses keep their ledger entries, only the
// changed, added and removed ones are drafted into proposals, and each
// built ticket carrying a changed or removed clause goes back to planning.
func (b *backend) intakeDelta(ctx context.Context, r api.IntakeRequest, sd store.IntakeDoc, upd []intake.Clause,
	clauses []store.IntakeClause) (api.IntakeDoc, error) {
	from, err := b.st.IntakeByVersion(ctx, r.Name, intake.Version(r.DeltaFrom))
	if err != nil {
		return api.IntakeDoc{}, apiErr(err)
	}
	old, err := b.keptClauses(ctx, from.ID)
	if err != nil {
		return api.IntakeDoc{}, err
	}
	carriers, err := b.carriers(ctx, from.ID)
	if err != nil {
		return api.IntakeDoc{}, err
	}
	marked, err := b.marked(ctx, from.ID)
	if err != nil {
		return api.IntakeDoc{}, err
	}
	delta := intake.Diff(old, upd)
	keep := map[string]string{}
	for _, p := range delta.Unchanged {
		keep[intake.ClauseID(r.Name, from.Version, p.Old)] = intake.ClauseID(r.Name, sd.Version, p.New)
	}
	drafted := keepMarks(r.Name, from.Version, sd.Version, delta, carriers, marked, keep)
	var proposals []store.IntakeProposal
	for _, p := range intake.Draft(r.Name, from.Version, sd.Version, drafted, carriers) {
		proposals = append(proposals, store.IntakeProposal{Kind: p.Kind, Ticket: p.Ticket,
			OldClause: p.OldClause, NewClause: p.NewClause, OldText: p.OldText, NewText: p.NewText})
	}
	d, err := b.st.CreateIntakeDelta(ctx, sd, clauses, store.IntakeDelta{From: from.ID, Keep: keep, Proposals: proposals})
	if err != nil {
		return api.IntakeDoc{}, intakeErr(err)
	}
	kept, err := b.st.IntakeProposals(ctx, d.ID)
	if err != nil {
		return api.IntakeDoc{}, err //nolint:wrapcheck // the store says what it was doing
	}
	sent, err := b.sendBack(ctx, r.By, d, kept)
	if err != nil {
		return api.IntakeDoc{}, err
	}
	out := toIntakeDoc(d)
	out.Delta = deltaAnswer(r.Name, from.Version, sd.Version, delta, kept, sent)
	return out, nil
}

// IntakeDelta is what the delta that kept intake id found, compared again
// from the two versions' kept clauses, with its proposals as they stand.
// Which tickets it sent back is only in the answer to the delta itself.
// An intake taken in whole, or unknown, wraps ErrNotFound.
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
	return *deltaAnswer(d.Name, from.Version, d.Version, intake.Diff(old, upd), ps, []api.SentBack{}), nil
}

// keptClauses are a kept document's clauses as intake reads them.
func (b *backend) keptClauses(ctx context.Context, id int64) ([]intake.Clause, error) {
	stored, err := b.st.IntakeClauses(ctx, id)
	if err != nil {
		return nil, apiErr(err)
	}
	out := make([]intake.Clause, len(stored))
	for i, c := range stored {
		out[i] = intake.Clause{Requirement: c.Requirement, Sentence: c.Sentence, Label: c.Label, Text: c.Text}
	}
	return out, nil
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

// marked are the clauses of an intake the ledger marks nothing to build or
// deferred.
func (b *backend) marked(ctx context.Context, id int64) (map[string]bool, error) {
	ledger, err := b.st.IntakeLedger(ctx, id)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	out := map[string]bool{}
	for _, e := range ledger {
		if e.State == store.LedgerNothing || e.State == store.LedgerDeferred {
			out[e.Clause] = true
		}
	}
	return out, nil
}

// keepMarks is d without its changed clauses that no ticket carries, the
// ledger marks, and whose words changed in form only, each added to keep
// instead: its mark holds for the new wording, so it moves there and no
// ticket is proposed for it.
func keepMarks(name, from, to string, d intake.Delta, carriers map[string][]string, marked map[string]bool, keep map[string]string) intake.Delta {
	var changed []intake.Pair
	for _, p := range d.Changed {
		oldID := intake.ClauseID(name, from, p.Old)
		if marked[oldID] && len(carriers[oldID]) == 0 && intake.SameInSubstance(p.Old, p.New) {
			keep[oldID] = intake.ClauseID(name, to, p.New)
			continue
		}
		changed = append(changed, p)
	}
	d.Changed = changed
	return d
}

func deltaAnswer(name, from, to string, d intake.Delta, ps []store.IntakeProposal, sent []api.SentBack) *api.IntakeDelta {
	clause := func(version string, c intake.Clause) api.Clause {
		return api.Clause{ID: intake.ClauseID(name, version, c), Requirement: c.Requirement, Sentence: c.Sentence, Label: c.Label, Text: c.Text}
	}
	out := &api.IntakeDelta{From: from, Unchanged: len(d.Unchanged), Changed: []api.ClauseChange{}, Added: []api.Clause{}, Removed: []api.Clause{},
		Proposals: make([]api.Proposal, len(ps)), SentBack: sent}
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

// sendBack puts back in the tracker's ready status, with what changed as
// its builder's instruction, each ticket a proposal edits or removes a
// clause of that afm already built and merged. The tracker is moved first,
// so a failed move sends nothing back, and is reported on the ticket.
func (b *backend) sendBack(ctx context.Context, by string, d store.IntakeDoc, ps []store.IntakeProposal) ([]api.SentBack, error) {
	changed := changedTickets(ps)
	out := []api.SentBack{}
	if len(changed) == 0 {
		return out, nil
	}
	newest, err := b.newestTickets(ctx)
	if err != nil {
		return nil, err
	}
	var q ticketQueue
	var qErr error
	for _, nt := range newest {
		key := nt.ticket.Key
		if nt.ticket.State != scheduler.StateDone || changed[key] == nil {
			continue
		}
		sb := api.SentBack{Ticket: key, Run: nt.run.ID}
		for _, p := range changed[key] {
			sb.Clauses = append(sb.Clauses, p.OldClause)
		}
		if q == nil && qErr == nil {
			q, qErr = b.cfg.Queue()
		}
		if err := b.sendOneBack(ctx, q, qErr, by, d, nt, changed[key]); err != nil {
			sb.Error = err.Error()
			b.cfg.Log.Warn("send a ticket back after a requirement changed", "ticket", key, "err", err)
		}
		out = append(out, sb)
	}
	return out, nil
}

// changedTickets are the edit and removal proposals by the ticket they change.
func changedTickets(ps []store.IntakeProposal) map[string][]store.IntakeProposal {
	out := map[string][]store.IntakeProposal{}
	for _, p := range ps {
		if p.Kind == intake.ProposeEdit || p.Kind == intake.ProposeRemove {
			out[p.Ticket] = append(out[p.Ticket], p)
		}
	}
	return out
}

func (b *backend) sendOneBack(ctx context.Context, q ticketQueue, qErr error, by string, d store.IntakeDoc, nt done, ps []store.IntakeProposal) error {
	key := nt.ticket.Key
	if qErr != nil {
		return fmt.Errorf("open the tracker: %w", qErr)
	}
	session, err := b.builderSession(ctx, nt.run.ID, key)
	if err != nil {
		return err
	}
	ready := b.cfg.Pack.Statuses.Ready
	if err := q.MoveTo(ctx, key, ready); err != nil {
		return fmt.Errorf("move it to %s: %w", ready, err)
	}
	doc := fmt.Sprintf("%s v%s", d.Name, d.Version)
	if err := q.Comment(ctx, key, fmt.Sprintf("A requirement this ticket carries changed in %s; afm sent it back to planning. "+
		"It is planned again once its criteria match, and its builder is told what changed.", doc)); err != nil {
		b.cfg.Log.Warn("comment on the ticket sent back", "ticket", key, "err", err)
	}
	if _, err := b.st.RequestResume(ctx, store.Resume{RunID: nt.run.ID, TicketKey: key, By: by, Note: changeNote(d, ps),
		Reason: "requirements it carries changed in " + doc, Session: session, PR: nt.ticket.PR}); err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	ev := requirementChanged{By: by, Doc: d.Name, Version: d.Version}
	for _, p := range ps {
		ev.Clauses = append(ev.Clauses, p.OldClause)
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("record the change: %w", err)
	}
	return b.event(ctx, nt.run.ID, EventRequirementChanged, key, string(body))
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
