package app

import (
	"context"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// placement is where new work from a new version goes: under the epic when
// the tracker has it as a ticket, and to its assignee. unread says why the
// epic could not be read as one.
type placement struct {
	epic   string
	ticket tracker.Ticket
	unread error
}

func underEpic(ctx context.Context, tr drafts.Tracker, epic string) placement {
	tk, err := tr.Get(ctx, epic)
	if err != nil {
		return placement{epic: epic, unread: err}
	}
	return placement{epic: epic, ticket: tk}
}

// assign gives the ticket key to the epic's assignee, returning why it was
// left unassigned, or "".
func (p placement) assign(ctx context.Context, tr drafts.Tracker, key string) string {
	left := func(why string) string { return fmt.Sprintf("%s was left unassigned: %s", key, why) }
	switch a, ok := tr.(tracker.Assigner); {
	case p.unread != nil:
		return left(fmt.Sprintf("the epic %s could not be read as a ticket: %v", p.epic, p.unread))
	case p.ticket.Assignee == "":
		return left(fmt.Sprintf("the epic %s has no assignee", p.epic))
	case !ok:
		return left("the tracker cannot assign tickets")
	default:
		if _, err := a.AssignAs(ctx, key, p.ticket.Key); err != nil {
			return left(err.Error())
		}
	}
	return ""
}

// assignNew gives each ticket a creation made, those in after with none in
// before, to the epic's assignee, returning why any was left unassigned.
func (p placement) assignNew(ctx context.Context, tr drafts.Tracker, before, after []drafts.Draft) []string {
	var left []string
	for i, d := range after {
		if d.Ticket == "" || before[i].Ticket != "" {
			continue
		}
		if why := p.assign(ctx, tr, d.Ticket); why != "" {
			left = append(left, why)
		}
	}
	return left
}

// raised is the ticket made for new work: its key, why it was left
// unassigned, its read-back's problem, and whether it was there already.
type raised struct {
	key, unassigned, problem string
	existed                  bool
}

// raise creates the ticket for draft d of intake id, now that a person has
// approved the change it carries. It creates that draft alone, so others
// still waiting do not hold it. One made already for the same work is
// returned instead of a second.
func (b *backend) raise(ctx context.Context, id int64, d store.IntakeDraft) (raised, error) {
	b.draftMu.Lock()
	defer b.draftMu.Unlock()
	rows, err := b.st.IntakeDrafts(ctx, id)
	if err != nil {
		return raised{}, apiErr(err)
	}
	same := func(r store.IntakeDraft) bool {
		return slices.Equal(r.Criteria, d.Criteria) && slices.Equal(r.Clauses, d.Clauses)
	}
	if i := slices.IndexFunc(rows, same); i >= 0 {
		if rows[i].Ticket != "" {
			return raised{key: rows[i].Ticket, existed: true}, nil
		}
		d.ID = rows[i].ID
	} else {
		d.State = string(drafts.StateApproved)
		if err := b.st.AddIntakeDraft(ctx, id, d); err != nil {
			return raised{}, draftErr(err)
		}
	}
	res, err := b.createLocked(ctx, id, api.CreateOptions{}, d.ID)
	if err != nil {
		return raised{}, err
	}
	for _, made := range res.Drafts {
		if made.ID != d.ID || made.Ticket == "" {
			continue
		}
		out := raised{key: made.Ticket, problem: made.Problem}
		if len(res.Unassigned) > 0 {
			out.unassigned = res.Unassigned[0]
		}
		return out, nil
	}
	return raised{}, fmt.Errorf("draft %s of intake %d was not created", d.ID, id)
}
