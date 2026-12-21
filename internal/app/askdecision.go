package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// AskDecision files one open decision as a question ticket in the pack's
// tracker, as questions = "tracker" files every one, and links the
// decision to it, so an answer there settles it. It runs only when a
// person asks. A decision already linked to a ticket files none and names
// that one; an answered one is refused. Its ticket is titled with its
// one-line question: o.Title, kept for it, or the asker's; with neither it
// is refused, never filed with its question cut short.
func (b *backend) AskDecision(ctx context.Context, id int64, o api.AskOptions) (api.PersonDecision, error) {
	// Two asks at once must not file two tickets.
	b.askMu.Lock()
	defer b.askMu.Unlock()
	d, err := b.st.PersonDecisionByID(ctx, id)
	if err != nil {
		return api.PersonDecision{}, apiErr(err)
	}
	if d.TrackerKey != "" {
		pd := toPersonDecision(d)
		pd.Asked = fmt.Sprintf("Decision %d is already asked in %s; no second ticket was filed.", d.ID, trackerRef(d.TrackerKey, d.TrackerURL))
		return pd, nil
	}
	if d.State != store.PersonDecisionOpen {
		return api.PersonDecision{}, fmt.Errorf("%w: decision %d is already answered by %s", api.ErrConflict, d.ID, d.AnsweredBy)
	}
	p := b.cfg.Pack
	f, err := b.questionFiler(p)
	if err != nil {
		return api.PersonDecision{}, fmt.Errorf("%w: the tracker cannot file questions: %w", api.ErrInvalid, err)
	}
	if d, err = b.titled(ctx, d, o.Title); err != nil {
		return api.PersonDecision{}, err
	}
	q := tracker.Query{Team: p.Tracker.Team, Project: p.Tracker.Project}
	// A person asking tries again, even once afm's own tries are spent.
	res, fileErr := decision.FileQuestions(ctx, b.st, f, q, []store.PersonDecision{d},
		decision.Filing{Now: b.now(), Force: true, Because: decision.BecauseAsked})
	if d, err = b.st.PersonDecisionByID(ctx, id); err != nil {
		return api.PersonDecision{}, apiErr(err)
	}
	if d.TrackerKey == "" {
		return api.PersonDecision{}, fmt.Errorf("ask decision %d in the tracker: %w", id, fileErr)
	}
	// Filed, but its parent, its assignee or a link failed: the question stands.
	if fileErr != nil {
		b.cfg.Log.Warn("set up an asked decision's question ticket", "decision", id, "err", fileErr)
	}
	pd := toPersonDecision(d)
	pd.Asked = fmt.Sprintf("Decision %d is asked in %s; an answer there settles it, and you can still answer in afm. %s",
		d.ID, trackerRef(d.TrackerKey, d.TrackerURL), assignedTo(res.Tickets[d.ID]))
	return pd, nil
}

// assignedTo says who question ticket t is assigned to: with nobody, nobody
// was told of it, so a person must be.
func assignedTo(t tracker.Ticket) string {
	switch {
	case t.Assignee != "":
		return fmt.Sprintf("It is assigned to %s.", t.Assignee)
	case t.Unassigned:
		return "It has no assignee, so nobody was told: assign it in the tracker."
	}
	return "The tracker did not say whether it has an assignee: check it there."
}

// titled is d with the one-line question title kept for it, or as it is
// when title is empty and its asker wrote one. With neither, or a title
// that is not a one-line question, asking is refused.
func (b *backend) titled(ctx context.Context, d store.PersonDecision, title string) (store.PersonDecision, error) {
	if title == "" {
		if _, err := d.OneLine(); err != nil {
			return d, fmt.Errorf("%w: %w; give one, afm decide ask %d \"<the question in one line>?\"", api.ErrInvalid, err, d.ID)
		}
		return d, nil
	}
	if err := b.st.SetPersonDecisionTitle(ctx, d.ID, title); err != nil {
		if errors.Is(err, store.ErrNoTitle) {
			return d, fmt.Errorf("%w: %w", api.ErrInvalid, err)
		}
		return d, apiErr(err)
	}
	d.Title = title
	return d, nil
}

// canAsk reports whether the pack's tracker can file a question ticket.
// Opening it reads no tickets.
func (b *backend) canAsk() bool {
	_, err := b.questionFiler(b.cfg.Pack)
	return err == nil
}

// askable reports whether d offers asking in the tracker: it is open, has
// no question ticket yet, and the tracker can file one.
func askable(d api.PersonDecision, canAsk bool) bool {
	return canAsk && d.State == store.PersonDecisionOpen && d.TrackerKey == ""
}

func withCanAsk(ds []api.PersonDecision, canAsk bool) []api.PersonDecision {
	for i := range ds {
		ds[i].CanAsk = askable(ds[i], canAsk)
	}
	return ds
}
