package linear

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const ownerQuery = `query IssueOwner($id: String!) {
  issue(id: $id) { assignee { id name } creator { id name } }
}`

const assignMutation = `mutation AssignIssue($id: String!, $assignee: String!) {
  issueUpdate(id: $id, input: {assigneeId: $assignee}) { success }
}`

type user struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FileQuestion creates q's question ticket, links it as blocking q.Blocks,
// and assigns it to the owner of q.Parent, when there is one. Assigning
// comes last, on a ticket already made, so an owner Linear will not assign
// never fails the filing: the ticket is returned with the error.
func (c *Client) FileQuestion(ctx context.Context, q tracker.Question) (tracker.Ticket, error) {
	t, err := tracker.FileQuestion(ctx, c, q)
	if t.Key == "" || q.Parent == "" {
		return t, err //nolint:wrapcheck // it says which question failed
	}
	assigned, assignErr := c.assignOwner(ctx, t, q.Parent)
	if assignErr != nil {
		assignErr = fmt.Errorf("assign question %s to the owner of %s: %w", t.Key, q.Parent, assignErr)
	}
	return assigned, errors.Join(err, assignErr)
}

// assignOwner assigns t to parent's owner and returns it as read back; t is
// returned as it was when there is no owner or assigning fails.
func (c *Client) assignOwner(ctx context.Context, t tracker.Ticket, parent string) (tracker.Ticket, error) {
	owner, err := c.ownerOf(ctx, parent)
	if err != nil || owner == nil {
		return t, err
	}
	return c.assign(ctx, t, *owner)
}

// AssignAs gives key the assignee of from, and only the assignee: who
// created an unassigned ticket does not own the work under it.
func (c *Client) AssignAs(ctx context.Context, key, from string) (tracker.Ticket, error) {
	src, err := c.getIssue(ctx, from)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("assign %s as %s: %w", key, from, err)
	}
	if src.assigneeID == "" {
		return tracker.Ticket{}, fmt.Errorf("assign %s as %s: %w", key, from, tracker.ErrNoAssignee)
	}
	got, err := c.getIssue(ctx, key)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("assign %s as %s: %w", key, from, err)
	}
	assigned, err := c.assign(ctx, got.Ticket, user{ID: src.assigneeID, Name: src.Assignee})
	if err != nil {
		return assigned, fmt.Errorf("assign %s as %s: %w", key, from, err)
	}
	return assigned, nil
}

// assign assigns t to owner and returns it as read back; t is returned as it
// was when assigning fails.
func (c *Client) assign(ctx context.Context, t tracker.Ticket, owner user) (tracker.Ticket, error) {
	var out struct {
		IssueUpdate struct {
			Success bool `json:"success"`
		} `json:"issueUpdate"`
	}
	// A ticket made but not read back has only its key, which Linear's
	// issueUpdate takes as well as an id.
	vars := map[string]any{"id": cmp.Or(t.ID, t.Key), "assignee": owner.ID}
	if err := c.do(ctx, assignMutation, vars, &out); err != nil {
		return t, err
	}
	if !out.IssueUpdate.Success {
		return t, errNoSuccess
	}
	got, err := c.getIssue(ctx, t.Key)
	if err != nil {
		return t, fmt.Errorf("read back: %w", err)
	}
	if got.assigneeID != owner.ID {
		return got.Ticket, fmt.Errorf("read back assigned to %q, want %q: %w", got.Assignee, owner.Name, tracker.ErrReadBack)
	}
	return got.Ticket, nil
}

// ownerOf is who owns the issue key: its assignee, else its creator, nil
// when it has neither, as one an integration made.
func (c *Client) ownerOf(ctx context.Context, key string) (*user, error) {
	var out struct {
		Issue *struct {
			Assignee *user `json:"assignee"`
			Creator  *user `json:"creator"`
		} `json:"issue"`
	}
	if err := c.do(ctx, ownerQuery, map[string]any{"id": key}, &out); err != nil {
		return nil, err
	}
	if out.Issue == nil {
		return nil, fmt.Errorf("find %s: %w", key, ErrNotFound)
	}
	return cmp.Or(out.Issue.Assignee, out.Issue.Creator), nil
}
