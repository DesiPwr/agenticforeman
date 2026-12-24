package app

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// ticketEditor is what an approved proposal needs of the tracker. Criteria
// are rewritten only when it is also a tracker.DescriptionWriter.
type ticketEditor interface {
	Get(ctx context.Context, key string) (tracker.Ticket, error)
	Comment(ctx context.Context, key, body string) error
}

// stage is how far a ticket's work has gone, which decides whether an
// approved change may still edit it.
type stage int

const (
	notStarted stage = iota
	inProgress
	// outOfReach is work under way that no builder can be told of.
	outOfReach
	finished
)

// closedToEdits says whether a change gets a follow-up ticket rather than
// being written into its own: written there, work at this stage would miss
// it.
func (s stage) closedToEdits() bool { return s == outOfReach || s == finished }

// qaStatus is a tracker status a tester works in, such as "In QA".
var qaStatus = regexp.MustCompile(`(?i)\bqa\b`)

// ApproveProposal applies a proposal to the ledger, then takes it to the
// tracker; the approval stands whatever the tracker does, and the answer
// says what reached it. A new ticket approved without naming one that
// exists is created first, and the proposal stays open if that fails.
func (b *backend) ApproveProposal(ctx context.Context, id int64, r api.ApproveRequest) (api.Proposal, error) {
	open, err := b.st.GetProposal(ctx, id)
	if err != nil {
		return api.Proposal{}, apiErr(err)
	}
	if open.State == store.ProposalProposed && open.Kind == intake.ProposeTicket && open.Ticket == "" && strings.TrimSpace(r.Ticket) == "" {
		return b.approveNewTicket(ctx, open, r.By)
	}
	if err := b.st.ApproveProposal(ctx, id, r.By, r.Ticket); err != nil {
		return api.Proposal{}, intakeErr(err)
	}
	p, err := b.st.GetProposal(ctx, id)
	if err != nil {
		return api.Proposal{}, apiErr(err)
	}
	out := toProposal(p)
	// The tracker is told of the clause the ticket carries now, which may
	// be later than the proposal's.
	now := p
	var problem string
	if p.NewClause != "" {
		at, why := b.bringUp(ctx, p.Ticket, p.NewClause)
		now.NewClause, problem = at.clause, why
		out.Carried, out.Next = at.clause, at.next
	}
	t := b.toTracker(ctx, now, r.By)
	t.Problem = joinProblems(t.Problem, problem)
	if t.Problem != "" {
		b.cfg.Log.Warn("an approved proposal did not fully reach the tracker", "proposal", id, "ticket", p.Ticket, "problem", t.Problem)
	}
	out.Tracker = &t
	return out, nil
}

// approveNewTicket creates the ticket a new clause asks for and records it
// as carrying the clause.
func (b *backend) approveNewTicket(ctx context.Context, p store.IntakeProposal, by string) (api.Proposal, error) {
	d, err := b.st.GetIntake(ctx, p.DocID)
	if err != nil {
		return api.Proposal{}, apiErr(err)
	}
	settled, err := b.settledNewClause(ctx, p)
	if err != nil {
		return api.Proposal{}, err
	}
	if settled.Settled() {
		return api.Proposal{}, fmt.Errorf("%w: no ticket is needed: %s", api.ErrConflict, settled.Superseded())
	}
	made, err := b.raise(ctx, d.ID, store.IntakeDraft{ID: fmt.Sprintf("N%d", p.ID),
		Summary:  fmt.Sprintf("%s, new in %s v%s", p.NewClause, d.Name, d.Version),
		Criteria: []string{oneLine(p.NewText)}, Clauses: []string{p.NewClause}})
	if err != nil {
		return api.Proposal{}, fmt.Errorf("create a ticket for %s: %w", p.NewClause, err)
	}
	if err := b.st.ApproveProposal(ctx, p.ID, by, made.key); err != nil {
		return api.Proposal{}, intakeErr(err)
	}
	got, err := b.st.GetProposal(ctx, p.ID)
	if err != nil {
		return api.Proposal{}, apiErr(err)
	}
	out := toProposal(got)
	at, problem := b.bringUp(ctx, made.key, p.NewClause)
	out.Carried, out.Next = at.clause, at.next
	out.Tracker = &api.ProposalTracker{Action: api.TrackerCreated, Created: made.key, Unassigned: made.unassigned,
		Problem: joinProblems(made.problem, problem)}
	return out, nil
}

// approval is one approved edit or removal on its way to its ticket.
type approval struct {
	b  *backend
	ed ticketEditor
	d  store.IntakeDoc
	p  store.IntakeProposal
	tk tracker.Ticket
	by string
}

// toTracker writes an approved edit or removal to its ticket as far as its
// work allows: an open ticket is rewritten (an edit) or commented (a
// removal), and its builder told when it is under way. A finished one is not
// touched at all and gets a follow-up ticket instead, as does work under way
// that no builder can be told of.
func (b *backend) toTracker(ctx context.Context, p store.IntakeProposal, by string) api.ProposalTracker {
	if p.Kind != intake.ProposeEdit && p.Kind != intake.ProposeRemove {
		return api.ProposalTracker{Action: api.TrackerNone}
	}
	failed := func(what string, err error) api.ProposalTracker {
		return api.ProposalTracker{Action: api.TrackerNone, Problem: fmt.Sprintf("%s: %v; nothing was written to %s", what, err, p.Ticket)}
	}
	d, err := b.st.GetIntake(ctx, p.DocID)
	if err != nil {
		return failed("read the delta", err)
	}
	// A version taken in whole names no version it was compared with: the
	// ticket was built on the one its old clause is of.
	if d.DeltaFrom == "" {
		old, err := b.st.ClauseIntake(ctx, p.OldClause)
		if err != nil {
			return failed("find the version "+p.OldClause+" is of", err)
		}
		d.DeltaFrom = old.Version
	}
	ed, err := b.cfg.Editor()
	if err != nil {
		return failed("open the tracker", err)
	}
	tk, err := ed.Get(ctx, p.Ticket)
	if err != nil {
		return failed("read "+p.Ticket, err)
	}
	st, nt, err := b.stageOf(ctx, tk)
	if err != nil {
		return failed("find how far "+p.Ticket+" is", err)
	}
	a := approval{b: b, ed: ed, d: d, p: p, tk: tk, by: by}
	var out api.ProposalTracker
	switch {
	case st.closedToEdits():
		out = a.followUp(ctx, st)
	case p.Kind == intake.ProposeEdit:
		out = a.rewrite(ctx)
	default:
		out = a.removal(ctx)
	}
	out.Status = tk.Status
	if st == inProgress {
		out.Told, out.Problem = a.tell(ctx, nt, out.Problem)
	}
	return out
}

// stageOf is how far tk's work is. It is finished when its status is Ready
// for QA or later (see pastQA), or when afm merged it and the status does
// not reopen the work: a team may move a shipped ticket on to statuses afm
// does not know, such as Deployed. Building or in review is in progress, or
// out of reach (see unreachable). It returns afm's record, if any.
func (b *backend) stageOf(ctx context.Context, tk tracker.Ticket) (stage, *done, error) {
	newest, err := b.newestTickets(ctx)
	if err != nil {
		return notStarted, nil, err
	}
	var nt *done
	if i := slices.IndexFunc(newest, func(d done) bool { return d.ticket.Key == tk.Key }); i >= 0 {
		nt = &newest[i]
	}
	s := b.cfg.Pack.Statuses
	is := func(name string) bool { return name != "" && tk.Status == name }
	switch {
	case pastQA(tk.Status, s.Done, s.QAFailed),
		nt != nil && nt.ticket.State == scheduler.StateDone && !reopens(tk.Status, s):
		return finished, nt, nil
	case nt != nil && runLive(nt.run) && slices.Contains([]string{scheduler.StateQueued, scheduler.StateBuilding, scheduler.StateReview}, nt.ticket.State),
		is(s.Building), is(s.Review):
		if unreachable(tk.Status, s.Review, nt) {
			return outOfReach, nt, nil
		}
		return inProgress, nt, nil
	}
	return notStarted, nt, nil
}

// reopens says whether status is one of the pack's that puts a ticket's work
// back with afm: ready, building, in review or QA failed.
func reopens(status string, s pack.Statuses) bool {
	return status != "" && slices.ContainsFunc([]string{s.Ready, s.Building, s.Review, s.QAFailed},
		func(name string) bool { return strings.EqualFold(name, status) })
}

// unreachable says whether the work under way on a ticket has nobody to tell
// of a change: afm's builder has no turn running or to come while its work is
// neither merged nor closed, or the ticket is in review, built by anyone. A
// ticket a person has in progress, and one reopened after a merge, have no
// work waiting to ship, so they can be edited.
func unreachable(status, review string, nt *done) bool {
	if nt != nil {
		if _, pending := builderReach(nt.run, nt.ticket); pending {
			return false
		}
		if s := nt.ticket.State; s != scheduler.StateDone && s != scheduler.StateClosed {
			return true
		}
	}
	return review != "" && strings.EqualFold(status, review)
}

// comment is what the ticket is told about the change.
func (a approval) comment() string {
	did := "changed"
	if a.p.Kind == intake.ProposeRemove {
		did = "removed"
	}
	return fmt.Sprintf("%s v%s %s a requirement this ticket carries, and %s approved that.", a.d.Name, a.d.Version, did, cmpBy(a.by))
}

func cmpBy(by string) string {
	if by == "" {
		return "a person"
	}
	return by
}

// rewrite writes the ticket's criteria with the changed clause's new
// wording, and its clause id, reads them back, and comments the change. It
// starts from the description as the tracker has it, so the rest of the
// ticket, which a person may have edited there, is kept unless the change
// itself rewrites it (a clause id it names); the answer says which. A tracker that cannot rewrite, or a read-back that misses
// them, leaves the change in the operator's inbox, with no comment.
func (a approval) rewrite(ctx context.Context) api.ProposalTracker {
	out := api.ProposalTracker{Action: api.TrackerUpdated, Description: api.DescriptionKept}
	key := a.tk.Key
	criteria := bulleted(reword(tracker.CriteriaItems(a.tk.Description), oneLine(a.p.OldText), oneLine(a.p.NewText)))
	desc := tracker.ReplaceCriteria(strings.ReplaceAll(a.tk.Description, a.p.OldClause, a.p.NewClause), criteria)
	if tracker.Narrative(desc) != tracker.Narrative(a.tk.Description) {
		out.Description = api.DescriptionRewritten
	}
	if w, ok := a.ed.(tracker.DescriptionWriter); ok {
		out.Problem = a.write(ctx, w, desc)
	} else {
		out.Problem = fmt.Sprintf("the tracker cannot rewrite %s's criteria", key)
	}
	if out.Problem != "" {
		return a.leaveToOperator(ctx, desc, out)
	}
	body := a.comment() + " Its acceptance criteria were updated to match."
	if out.Description == api.DescriptionRewritten {
		body += fmt.Sprintf(" Its description now names %s instead of %s.", a.p.NewClause, a.p.OldClause)
	}
	return a.post(ctx, body, out)
}

// leaveToOperator keeps the criteria change from the ticket's to desc's,
// which could not be written, in the operator's inbox.
func (a approval) leaveToOperator(ctx context.Context, desc string, out api.ProposalTracker) api.ProposalTracker {
	was, now := tracker.CriteriaItems(a.tk.Description), tracker.CriteriaItems(desc)
	missing := func(items, others []string) []string {
		return slices.DeleteFunc(slices.Clone(items), func(i string) bool {
			return slices.ContainsFunc(others, func(o string) bool { return tracker.SameCriterion(i, o) })
		})
	}
	e := store.CriteriaEdit{Ticket: a.tk.Key, Add: missing(now, was), Remove: missing(was, now), Why: out.Problem}
	if len(e.Add)+len(e.Remove) == 0 {
		return out
	}
	if _, err := a.b.st.AddCriteriaEdit(ctx, e); err != nil {
		out.Problem = joinProblems(out.Problem, err.Error())
		return out
	}
	out.Problem += "; the change is in the inbox"
	return out
}

// write sets the description and reads it back, returning what a person
// must fix, or "".
func (a approval) write(ctx context.Context, w tracker.DescriptionWriter, desc string) string {
	key := a.tk.Key
	if err := w.SetDescription(ctx, key, desc); err != nil {
		return fmt.Sprintf("rewriting %s's criteria failed, left for a person: %v", key, err)
	}
	got, err := a.ed.Get(ctx, key)
	if err != nil {
		return fmt.Sprintf("%s's criteria were written but could not be read back, left for a person: %v", key, err)
	}
	if !slices.Contains(tracker.CriteriaItems(got.Description), oneLine(a.p.NewText)) {
		return fmt.Sprintf("%s's criteria were written but the read-back does not find the new one; left for a person to check", key)
	}
	return ""
}

// followUp creates a ticket for the change to work closed to edits, unless
// an open ticket carries the clause and takes it, or one was made already.
// Work out of reach is told on its ticket and the follow-up waits for it; a
// finished ticket is left exactly as it is.
func (a approval) followUp(ctx context.Context, st stage) api.ProposalTracker {
	none := api.ProposalTracker{Action: api.TrackerNone}
	if a.p.Kind == intake.ProposeEdit && a.takenByAnother(ctx) {
		return none
	}
	made, err := a.b.raise(ctx, a.d.ID, a.followUpDraft(st))
	out := api.ProposalTracker{Action: api.TrackerFollowUp, FollowUp: fmt.Sprintf("F%d", a.p.ID),
		Created: made.key, Unassigned: made.unassigned, Problem: made.problem}
	switch {
	case err != nil:
		out.Problem = fmt.Sprintf("create the follow-up to %s: %v; if it waits with intake %d's drafts, create it with afm intake drafts create %d",
			a.tk.Key, err, a.d.ID, a.d.ID)
		return out
	case made.existed:
		return none
	}
	// The follow-up carries the change from here, so a later one is its to
	// take as well.
	if a.p.Kind == intake.ProposeEdit {
		_, problem := a.b.bringUp(ctx, made.key, a.p.NewClause)
		out.Problem = joinProblems(out.Problem, problem)
	}
	if st != outOfReach {
		return out
	}
	return a.post(ctx, a.comment()+fmt.Sprintf(" Its work is under way, so afm did not edit it: %s carries the change.", made.key), out)
}

// takenByAnother says whether an open ticket carries the changed clause
// too, so approving its own edit delivers the change.
func (a approval) takenByAnother(ctx context.Context) bool {
	for _, clause := range []string{a.p.OldClause, a.p.NewClause} {
		keys, err := a.b.st.CarriedBy(ctx, clause)
		if err != nil {
			a.b.cfg.Log.Warn("find the tickets carrying a changed clause", "clause", clause, "err", err)
			continue
		}
		if slices.ContainsFunc(keys, func(k string) bool { return k != a.p.Ticket && !a.b.followsUp(ctx, k) }) {
			return true
		}
	}
	return false
}

// followUpDraft is the ticket carrying only this change.
func (a approval) followUpDraft(st stage) store.IntakeDraft {
	key := a.tk.Key
	d := store.IntakeDraft{ID: fmt.Sprintf("F%d", a.p.ID),
		Summary:     fmt.Sprintf("Follow-up to %s: %s changed in %s v%s", key, a.p.NewClause, a.d.Name, a.d.Version),
		Description: fmt.Sprintf("%s was built on v%s of %s; this ticket carries only what changed.\n\n%s", key, a.d.DeltaFrom, a.d.Name, clauseChange(a.p)),
		Criteria:    []string{oneLine(a.p.NewText)}, Clauses: []string{a.p.NewClause}}
	if a.p.Kind == intake.ProposeRemove {
		d.Summary = fmt.Sprintf("Follow-up to %s: %s was removed in %s v%s", key, a.p.OldClause, a.d.Name, a.d.Version)
		d.Criteria, d.Clauses = []string{"No longer required, so remove it: " + oneLine(a.p.OldText)}, nil
	}
	if st == outOfReach {
		d.DependsOn = []string{key}
	}
	return d
}

// removal comments the removed clause on an open ticket and proposes
// dropping the criterion that carried it. Nothing is deleted.
func (a approval) removal(ctx context.Context) api.ProposalTracker {
	out := api.ProposalTracker{Action: api.TrackerCommented, Drop: carrying(tracker.CriteriaItems(a.tk.Description), oneLine(a.p.OldText))}
	body := a.comment() + fmt.Sprintf(" Please drop the criterion %q, because afm has not edited the ticket.", out.Drop)
	return a.post(ctx, body, out)
}

// post comments body on the ticket, adding a failure to out's problem.
func (a approval) post(ctx context.Context, body string, out api.ProposalTracker) api.ProposalTracker {
	if err := a.ed.Comment(ctx, a.tk.Key, body); err != nil {
		out.Problem = joinProblems(out.Problem, fmt.Sprintf("comment on %s: %v", a.tk.Key, err))
	}
	return out
}

// tell sends the builder at work on the ticket what changed, returning
// whether it was told and problem with why not added.
func (a approval) tell(ctx context.Context, nt *done, problem string) (bool, string) {
	if nt == nil {
		return false, joinProblems(problem, "its builder was not told: afm is not building it")
	}
	rc, pending := builderReach(nt.run, nt.ticket)
	if !pending {
		return false, joinProblems(problem, "its builder was not told: "+rc.Reason)
	}
	_, err := a.b.st.SendMessage(ctx, store.Message{RunID: nt.run.ID, From: operator, To: hub.BuilderName(a.tk.Key), Kind: store.KindInfo,
		Body: changeNote(a.d, []store.IntakeProposal{a.p})})
	if err != nil {
		return false, joinProblems(problem, "its builder was not told: "+err.Error())
	}
	return true, problem
}

// joinProblems is both problems, either of which may be "".
func joinProblems(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + "; " + b
}

// reword replaces the old wording in each criterion carrying it, whole or
// within it, with the new; when none carries it the new one is added.
func reword(items []string, old, upd string) []string {
	out := slices.Clone(items)
	found := false
	for i, it := range out {
		if old != "" && strings.Contains(it, old) {
			out[i], found = strings.ReplaceAll(it, old, upd), true
		}
	}
	if !found {
		out = append(out, upd)
	}
	return out
}

// carrying is the criterion holding the old wording, or the wording itself
// when none does.
func carrying(items []string, old string) string {
	for _, it := range items {
		if strings.Contains(it, old) {
			return it
		}
	}
	return old
}

func bulleted(items []string) string {
	var b strings.Builder
	for _, it := range items {
		fmt.Fprintf(&b, "* %s\n", it)
	}
	return b.String()
}
