package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// DecideDraft approves, drops or edits one draft. Once no draft waits for
// a person, the approved ones are created with the server's pack.
func (b *backend) DecideDraft(ctx context.Context, id int64, draft string, d api.DraftDecision) (api.Draft, error) {
	b.draftMu.Lock()
	defer b.draftMu.Unlock()
	ds, err := b.loadDrafts(ctx, id)
	if err != nil {
		return api.Draft{}, err
	}
	i := indexOf(ds, draft)
	if i < 0 {
		return api.Draft{}, fmt.Errorf("intake %d has no draft %s: %w", id, draft, api.ErrNotFound)
	}
	if err := decide(&ds[i], d); err != nil {
		return api.Draft{}, draftErr(err)
	}
	if err := b.putDrafts(ctx, id, ds[i:i+1], d.By); err != nil {
		return api.Draft{}, err
	}
	if len(drafts.Undecided(ds)) > 0 {
		return apiDraft(storeDraft(ds[i], d.By)), nil
	}
	res, err := b.createLocked(ctx, id, api.CreateOptions{By: d.By})
	if i < len(res.Drafts) {
		return res.Drafts[i], err
	}
	return apiDraft(storeDraft(ds[i], d.By)), err
}

func decide(dr *drafts.Draft, d api.DraftDecision) error {
	switch d.Action {
	case api.DraftApprove:
		return drafts.Approve(dr) //nolint:wrapcheck // its errors name the draft
	case api.DraftDrop:
		return drafts.Drop(dr) //nolint:wrapcheck // as above
	case api.DraftEdit:
		if err := drafts.Unlink(dr, d.NotDependsOn); err != nil {
			return err //nolint:wrapcheck // as above
		}
		return drafts.Edit(dr, d.Title, d.Criteria, d.Description) //nolint:wrapcheck // as above
	}
	return fmt.Errorf("draft %s: unknown action %q: %w", dr.ID, d.Action, api.ErrInvalid)
}

// ApproveIntake approves every draft still waiting for a person, then
// creates the approved ones.
func (b *backend) ApproveIntake(ctx context.Context, id int64, o api.CreateOptions) (api.CreateResult, error) {
	b.draftMu.Lock()
	defer b.draftMu.Unlock()
	ds, err := b.loadDrafts(ctx, id)
	if err != nil {
		return api.CreateResult{}, err
	}
	var approved []drafts.Draft
	for i := range ds {
		if ds[i].State != drafts.StateDraft {
			continue
		}
		if err := drafts.Approve(&ds[i]); err != nil {
			return api.CreateResult{}, draftErr(err)
		}
		approved = append(approved, ds[i])
	}
	if err := b.putDrafts(ctx, id, approved, o.By); err != nil {
		return api.CreateResult{}, err
	}
	return b.createLocked(ctx, id, o)
}

// CreateIntakeTickets creates the approved drafts not yet in the tracker.
func (b *backend) CreateIntakeTickets(ctx context.Context, id int64, o api.CreateOptions) (api.CreateResult, error) {
	b.draftMu.Lock()
	defer b.draftMu.Unlock()
	return b.createLocked(ctx, id, o)
}

// createLocked creates, links and reads back the intake's approved drafts
// in its epic, keeping what was created even when a later one fails, and
// with it each clause's ticket in the ledger. only, when given, names the
// drafts to create, leaving the others as they are. A new version's tickets
// go under the epic and to its assignee. draftMu is held.
func (b *backend) createLocked(ctx context.Context, id int64, o api.CreateOptions, only ...string) (api.CreateResult, error) {
	doc, err := b.st.GetIntake(ctx, id)
	if err != nil {
		return api.CreateResult{}, apiErr(err)
	}
	ds, err := b.loadDrafts(ctx, id)
	if err != nil {
		return api.CreateResult{}, err
	}
	if len(only) > 0 {
		ds = slices.DeleteFunc(ds, func(d drafts.Draft) bool { return !slices.Contains(only, d.ID) })
	}
	p, err := b.packOf(ctx, o.Pack)
	if err != nil {
		return api.CreateResult{}, err
	}
	target := drafts.Target{Team: cmp.Or(o.Team, p.Tracker.Team), Project: doc.Epic, Status: p.Statuses.Ready}
	// Checked before the tracker is opened, so drafts still waiting never
	// need it.
	if err := drafts.Ready(target, ds); err != nil {
		return api.CreateResult{}, draftErr(err)
	}
	tr, err := b.creator(p)
	if err != nil {
		return api.CreateResult{}, fmt.Errorf("create the tickets of intake %d: open the tracker: %w", id, err)
	}
	var place placement
	if doc.DeltaFrom != "" {
		place = underEpic(ctx, tr, doc.Epic)
		target.Parent = place.ticket.Key
	}
	out, createErr := drafts.Create(ctx, tr, target, ds)
	var unassigned []string
	if doc.DeltaFrom != "" {
		unassigned = place.assignNew(ctx, tr, ds, out)
	}
	// Creating is no decision: who last decided on each draft is kept.
	if err := b.putDrafts(ctx, id, out, ""); err != nil {
		return api.CreateResult{}, errors.Join(createErr, err)
	}
	if createErr != nil {
		return api.CreateResult{}, draftErr(createErr)
	}
	for _, d := range drafts.Held(out) {
		b.cfg.Log.Warn("intake ticket held: its read-back failed", "intake", id, "draft", d.ID, "ticket", d.Ticket, "problem", d.Problem)
	}
	res := result(doc.Epic, target, out, o.By)
	res.Unassigned = unassigned
	return res, nil
}

func (b *backend) creator(p pack.Pack) (drafts.Tracker, error) {
	if b.cfg.Creator != nil {
		return b.cfg.Creator(p)
	}
	return openServerTracker(p, os.Getenv, b.cfg.Linear, b.st)
}

// result is the answer to a creation: every draft, the keys created, the
// held tickets and the command that plans the epic.
func result(epic string, t drafts.Target, ds []drafts.Draft, by string) api.CreateResult {
	r := api.CreateResult{Epic: epic}
	for _, d := range ds {
		a := apiDraft(storeDraft(d, by))
		r.Drafts = append(r.Drafts, a)
		if d.Ticket != "" {
			r.Created = append(r.Created, d.Ticket)
		}
		if d.State == drafts.StateHeld {
			r.Held = append(r.Held, a)
		}
	}
	r.Plan = fmt.Sprintf("afm plan --project %q", epic)
	if t.Team != "" {
		r.Plan += " --team " + t.Team
	}
	if t.Status != "" && t.Status != "Todo" {
		r.Plan += fmt.Sprintf(" --ready-state %q", t.Status)
	}
	return r
}

// loadDrafts reads an intake's drafts; none yet is an error, since there is
// nothing to decide on or create.
func (b *backend) loadDrafts(ctx context.Context, id int64) ([]drafts.Draft, error) {
	rows, err := b.st.IntakeDrafts(ctx, id)
	if err != nil {
		return nil, apiErr(err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("intake %d has no drafts yet: %w", id, api.ErrNotFound)
	}
	ds := make([]drafts.Draft, len(rows))
	for i, r := range rows {
		ds[i] = drafts.Draft{ID: r.ID, Summary: r.Summary, Kind: r.Kind, Repo: r.Repo, Size: r.Size, Description: r.Description, Criteria: r.Criteria,
			DependsOn: r.DependsOn, Reasons: r.Reasons, Clauses: r.Clauses, State: drafts.State(r.State), Ticket: r.Ticket, URL: r.URL, Problem: r.Problem}
	}
	return ds, nil
}

// putDrafts keeps ds as they now are.
func (b *backend) putDrafts(ctx context.Context, id int64, ds []drafts.Draft, by string) error {
	if len(ds) == 0 {
		return nil
	}
	rows := make([]store.IntakeDraft, len(ds))
	for i, d := range ds {
		rows[i] = storeDraft(d, by)
	}
	return draftErr(b.st.UpdateIntakeDrafts(ctx, id, rows))
}

func storeDraft(d drafts.Draft, by string) store.IntakeDraft {
	return store.IntakeDraft{ID: d.ID, Summary: d.Summary, Kind: d.Kind, Repo: d.Repo, Size: d.Size, Description: d.Description, Criteria: d.Criteria,
		DependsOn: d.DependsOn, Reasons: d.Reasons, Clauses: d.Clauses, State: string(d.State), Ticket: d.Ticket, URL: d.URL, Problem: d.Problem, DecidedBy: by}
}

// draftErr gives a store or drafts error the API's kind for it.
func draftErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("%w: %w", err, api.ErrNotFound)
	case errors.Is(err, store.ErrExists), errors.Is(err, drafts.ErrInTracker), errors.Is(err, drafts.ErrNotReady):
		return fmt.Errorf("%w: %w", err, api.ErrConflict)
	case errors.Is(err, drafts.ErrBadEdit):
		return fmt.Errorf("%w: %w", err, api.ErrInvalid)
	}
	return err
}

func indexOf(ds []drafts.Draft, id string) int {
	for i, d := range ds {
		if d.ID == id {
			return i
		}
	}
	return -1
}
