package app

import (
	"context"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// saveDrafts keeps what drafting wrote: its tickets as drafts, in the state
// the approval setting starts them in (waiting for a person, or approved
// under auto), and the clauses it marked nothing to build or deferred. It
// returns the clauses still uncarried. Its carried entries are not kept:
// the drafts citing a clause are what carry it, until they become tickets.
func (b *backend) saveDrafts(ctx context.Context, id int64, d intake.Drafts, l intake.Ledger, approval drafts.Approval) ([]string, error) {
	state := string(drafts.StateDraft)
	if approval == drafts.ApprovalAuto {
		state = string(drafts.StateApproved)
	}
	kept := make([]store.IntakeDraft, len(d.Tickets))
	for i, t := range d.Tickets {
		kept[i] = store.IntakeDraft{ID: t.ID, Summary: t.Title, Kind: t.Kind, Repo: t.Repo, Size: t.Size, Description: t.Description,
			Criteria: t.Criteria, DependsOn: t.DependsOn, Reasons: t.Reasons, Clauses: t.Clauses, State: state}
	}
	var marks []store.LedgerEntry
	for _, e := range l.Clauses {
		if e.Status != intake.Carried {
			marks = append(marks, store.LedgerEntry{Clause: e.Clause, State: storeState(e.Status), Reason: e.Reason})
		}
	}
	if err := b.st.SaveIntakeDrafts(ctx, id, kept, marks); err != nil {
		return nil, intakeErr(err)
	}
	led, err := b.IntakeLedger(ctx, id)
	return led.Uncarried, err
}

// IntakeDrafts lists an intake's drafts in the order drafted.
func (b *backend) IntakeDrafts(ctx context.Context, id int64) ([]api.Draft, error) {
	ds, err := b.st.IntakeDrafts(ctx, id)
	if err != nil {
		return nil, apiErr(err)
	}
	out := make([]api.Draft, len(ds))
	for i, d := range ds {
		out[i] = apiDraft(d)
	}
	return out, nil
}

func apiDraft(d store.IntakeDraft) api.Draft {
	reasons := d.Reasons
	if reasons == nil {
		reasons = map[string]string{}
	}
	return api.Draft{ID: d.ID, Summary: d.Summary, Kind: d.Kind, Repo: d.Repo, Size: d.Size, Description: d.Description,
		Criteria: orEmpty(d.Criteria), DependsOn: orEmpty(d.DependsOn), DependsOnReasons: reasons, Clauses: orEmpty(d.Clauses),
		State: d.State, Ticket: d.Ticket, URL: d.URL, Problem: d.Problem, CriteriaSource: d.CriteriaSource}
}

// IntakeLedger is every clause with what carries it: the drafts citing it,
// the tickets recorded against it, or a person's or drafting's mark.
func (b *backend) IntakeLedger(ctx context.Context, id int64) (api.IntakeLedger, error) {
	cs, err := b.st.IntakeClauses(ctx, id)
	if err != nil {
		return api.IntakeLedger{}, apiErr(err)
	}
	ds, err := b.st.IntakeDrafts(ctx, id)
	if err != nil {
		return api.IntakeLedger{}, apiErr(err)
	}
	es, err := b.st.IntakeLedger(ctx, id)
	if err != nil {
		return api.IntakeLedger{}, apiErr(err)
	}
	rows := intake.Coverage(indexedClauses(cs, nil), draftTickets(ds), ledgerMarks(es))
	out := api.IntakeLedger{ID: id, Rows: make([]api.LedgerRow, len(rows)),
		Uncarried: orEmpty(intake.Uncarried(rows)), Flagged: orEmpty(intake.Flagged(rows))}
	for i, r := range rows {
		c := cs[i]
		out.Rows[i] = api.LedgerRow{Clause: api.Clause{ID: c.ID, Requirement: c.Requirement, Sentence: c.Sentence, Label: c.Label, Text: c.Text},
			Status: storeState(r.Status), Drafts: r.Drafts, Tickets: r.Tickets, Reason: r.Reason, Flags: r.Flags}
	}
	return out, nil
}

func draftTickets(ds []store.IntakeDraft) []intake.DraftTicket {
	out := make([]intake.DraftTicket, len(ds))
	for i, d := range ds {
		out[i] = intake.DraftTicket{ID: d.ID, Title: d.Summary, Kind: d.Kind, Repo: d.Repo, Size: d.Size,
			Criteria: d.Criteria, DependsOn: d.DependsOn, Clauses: d.Clauses}
	}
	return out
}

// ledgerMarks are the store's ledger entries as the drafting contract
// names their states.
func ledgerMarks(es []store.LedgerEntry) []intake.LedgerEntry {
	out := make([]intake.LedgerEntry, len(es))
	for i, e := range es {
		out[i] = intake.LedgerEntry{Clause: e.Clause, Status: intakeState(e.State), Reason: e.Reason}
		if e.Ticket != "" {
			out[i].Tickets = []string{e.Ticket}
		}
	}
	return out
}

// The drafting contract says nothing_to_build where the store and the API
// say nothing; every other state is spelled the same.
func storeState(s string) string {
	if s == intake.NothingToBuild {
		return store.LedgerNothing
	}
	return s
}

func intakeState(s string) string {
	if s == store.LedgerNothing {
		return intake.NothingToBuild
	}
	return s
}

func orEmpty(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}
