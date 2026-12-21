package linear

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const getQuery = `query IssueGet($id: String!) {
  issue(id: $id) {
    id identifier title url description priority
    state { name } project { name } parent { identifier } assignee { id name } labels(first: 50) { nodes { name } }
  }
}`

// issue is one ticket as Get reads it, with the project Create checks and
// the assignee's id FileQuestion checks.
type issue struct {
	tracker.Ticket
	project    string
	assigneeID string
}

// Get fetches one ticket by key, with its status and labels.
func (c *Client) Get(ctx context.Context, key string) (tracker.Ticket, error) {
	is, err := c.getIssue(ctx, key)
	if err != nil {
		return tracker.Ticket{}, err
	}
	return is.Ticket, nil
}

func (c *Client) getIssue(ctx context.Context, key string) (issue, error) {
	var out struct {
		Issue *struct {
			ID          string  `json:"id"`
			Identifier  string  `json:"identifier"`
			Title       string  `json:"title"`
			URL         string  `json:"url"`
			Description *string `json:"description"`
			Priority    float64 `json:"priority"`
			State       struct {
				Name string `json:"name"`
			} `json:"state"`
			Project *struct {
				Name string `json:"name"`
			} `json:"project"`
			Parent *struct {
				Identifier string `json:"identifier"`
			} `json:"parent"`
			Assignee *user `json:"assignee"`
			Labels   struct {
				Nodes []struct {
					Name string `json:"name"`
				} `json:"nodes"`
			} `json:"labels"`
		} `json:"issue"`
	}
	if err := c.do(ctx, getQuery, map[string]any{"id": key}, &out); err != nil {
		return issue{}, fmt.Errorf("get %s: %w", key, err)
	}
	n := out.Issue
	if n == nil {
		return issue{}, fmt.Errorf("get %s: %w", key, ErrNotFound)
	}
	is := issue{Ticket: tracker.Ticket{
		ID: n.ID, Key: n.Identifier, Title: n.Title, URL: n.URL,
		Priority: int(n.Priority), Status: n.State.Name,
		Unassigned: n.Assignee == nil,
	}}
	if n.Assignee != nil {
		is.Assignee, is.assigneeID = n.Assignee.Name, n.Assignee.ID
	}
	if n.Description != nil {
		is.Description = *n.Description
	}
	if n.Project != nil {
		is.project = n.Project.Name
	}
	if n.Parent != nil {
		is.Parent = n.Parent.Identifier
	}
	for _, l := range n.Labels.Nodes {
		is.Labels = append(is.Labels, l.Name)
	}
	return is, nil
}
