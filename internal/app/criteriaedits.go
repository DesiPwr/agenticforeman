package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// criteriaEditItems are the criteria edits afm could not write, oldest
// first, whatever became of the run that met each.
func (b *backend) criteriaEditItems(ctx context.Context) ([]api.InboxItem, error) {
	edits, err := b.st.OpenCriteriaEdits(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	var items []api.InboxItem
	for _, e := range edits {
		var text strings.Builder
		fmt.Fprintf(&text, "%s: change its acceptance criteria, which afm could not edit: %s", e.Ticket, oneLine(e.Why))
		for _, c := range e.Add {
			text.WriteString("\nAdd: " + c)
		}
		for _, c := range e.Remove {
			text.WriteString("\nRemove: " + c)
		}
		fmt.Fprintf(&text, "\nOnce made: afm inbox made %d. To have afm try again: afm inbox retry %d", e.ID, e.ID)
		since := e.CreatedAt
		items = append(items, api.InboxItem{Kind: api.InboxCriteriaEdit, Subject: e.Ticket, Ticket: e.Ticket, RunID: e.RunID,
			CriteriaEdit: e.ID, Reason: "afm could not edit them: " + oneLine(e.Why), Text: text.String(), Since: &since})
	}
	return items, nil
}

// MarkCriteriaEditMade closes pending edit id, which a person made.
func (b *backend) MarkCriteriaEditMade(ctx context.Context, id int64, by string) (api.CriteriaEditResult, error) {
	e, err := b.st.OpenCriteriaEdit(ctx, id)
	if err != nil {
		return api.CriteriaEditResult{}, criteriaEditErr(err)
	}
	return b.closeCriteriaEdit(ctx, e, by)
}

// RetryCriteriaEdit writes pending edit id to its ticket and closes it. One
// that fails stays pending, saying why it failed this time.
func (b *backend) RetryCriteriaEdit(ctx context.Context, id int64, by string) (api.CriteriaEditResult, error) {
	e, err := b.st.OpenCriteriaEdit(ctx, id)
	if err != nil {
		return api.CriteriaEditResult{}, criteriaEditErr(err)
	}
	ed, err := b.editorOf(ctx, e)
	if err == nil {
		err = writeCriteriaEdit(ctx, ed, e)
	}
	if err != nil {
		e.Why = err.Error()
		if _, kerr := b.st.AddCriteriaEdit(ctx, e); kerr != nil {
			b.cfg.Log.Warn("keep why a criteria edit failed again", "ticket", e.Ticket, "err", kerr)
		}
		return api.CriteriaEditResult{}, fmt.Errorf("%w: editing %s's criteria failed again, so it stays in the inbox: %w",
			api.ErrConflict, e.Ticket, err)
	}
	return b.closeCriteriaEdit(ctx, e, by)
}

func (b *backend) closeCriteriaEdit(ctx context.Context, e store.CriteriaEdit, by string) (api.CriteriaEditResult, error) {
	if err := b.st.CloseCriteriaEdit(ctx, e.ID, by); err != nil {
		return api.CriteriaEditResult{}, criteriaEditErr(err)
	}
	b.cfg.Log.Info("criteria edit closed", "ticket", e.Ticket, "edit", e.ID, "by", by)
	return api.CriteriaEditResult{ID: e.ID, Ticket: e.Ticket, By: by}, nil
}

func criteriaEditErr(err error) error {
	if errors.Is(err, store.ErrEditClosed) {
		return fmt.Errorf("%w: %w", api.ErrConflict, err)
	}
	return apiErr(err)
}

// editorOf is the tracker of e's ticket: the one its run used, from the
// run's pack and repository, else the server's.
func (b *backend) editorOf(ctx context.Context, e store.CriteriaEdit) (ticketEditor, error) {
	if e.RunID == 0 {
		return b.cfg.Editor()
	}
	r, err := b.st.GetRun(ctx, e.RunID)
	if errors.Is(err, store.ErrNotFound) {
		return b.cfg.Editor()
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	o, ok, err := b.runOptionsOf(ctx, r, e.Ticket)
	if err != nil {
		return nil, err
	}
	if !ok {
		return b.cfg.Editor()
	}
	p := b.cfg.Pack
	if o.Pack != "" {
		if p, err = b.packOf(ctx, o.Pack); err != nil {
			return nil, err
		}
	}
	// As the run opened it: with no repository in the pack, its tickets are
	// the run's own repository's issues, whether or not a project keeps it.
	own := p.ForRepo(o.GitHubRepo, o.Team)
	if o.Pack == "" && own.Tracker.Repo == p.Tracker.Repo {
		return b.cfg.Editor()
	}
	return openServerTracker(own, os.Getenv, b.cfg.Linear, b.st)
}

// pendingChange is what of e a ticket with items still lacks, and the items
// it would then have.
func pendingChange(items []string, e store.CriteriaEdit) ([]string, tracker.CriteriaEdit) {
	var change tracker.CriteriaEdit
	for _, c := range e.Remove {
		if found, err := tracker.FindCriterion(items, c); err == nil {
			change.Remove = append(change.Remove, found)
			items = slices.DeleteFunc(items, func(i string) bool { return i == found })
		}
	}
	for _, c := range e.Add {
		if !slices.ContainsFunc(items, func(i string) bool { return tracker.SameCriterion(i, c) }) {
			change.Add = append(change.Add, c)
			items = append(items, c)
		}
	}
	return items, change
}

// writeCriteria makes t's criteria read as items do, by its description or
// else the tracker's own write of change.
func writeCriteria(ctx context.Context, ed ticketEditor, t tracker.Ticket, items []string, change tracker.CriteriaEdit) error {
	switch w := ed.(type) {
	case tracker.DescriptionWriter:
		if len(items) == 0 {
			return errors.New("the edit would leave the ticket no criteria")
		}
		return w.SetDescription(ctx, t.Key, tracker.ReplaceCriteria(t.Description, tracker.FormatItems(items))) //nolint:wrapcheck // the caller says what it was writing
	case tracker.CriteriaWriter:
		return w.EditCriteria(ctx, t.Key, change) //nolint:wrapcheck // as above
	}
	return errors.New("the tracker cannot edit criteria")
}

// writeCriteriaEdit makes e on its ticket and reads it back. What is
// already there, or already gone, is not written again.
func writeCriteriaEdit(ctx context.Context, ed ticketEditor, e store.CriteriaEdit) error {
	t, err := ed.Get(ctx, e.Ticket)
	if err != nil {
		return fmt.Errorf("read %s: %w", e.Ticket, err)
	}
	items, change := pendingChange(tracker.CriteriaItems(t.Description), e)
	if len(change.Add)+len(change.Remove) > 0 {
		if err := writeCriteria(ctx, ed, t, items, change); err != nil {
			return fmt.Errorf("write %s's criteria: %w", e.Ticket, err)
		}
	}
	if t, err = ed.Get(ctx, e.Ticket); err != nil {
		return fmt.Errorf("read back %s: %w", e.Ticket, err)
	}
	want := tracker.CriteriaEdit{Add: e.Add, Remove: e.Remove}
	if err := tracker.CheckEdited(tracker.CriteriaItems(t.Description), want); err != nil {
		return fmt.Errorf("%s %w", e.Ticket, err)
	}
	return nil
}
