package linear

import (
	"context"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const createLookupQuery = `query CreateLookup($team: String!, $project: String!, $labels: [String!]!) {
  teams(first: 1, filter: {key: {eq: $team}}) { nodes { id states(first: 250) { nodes { id name } } } }
  projects(first: 2, filter: {name: {eq: $project}}) { nodes { id } }
  issueLabels(first: 250, filter: {name: {in: $labels}}) { nodes { id name team { key } } }
}`

const createMutation = `mutation CreateIssue($input: IssueCreateInput!) {
  issueCreate(input: $input) { success issue { identifier } }
}`

// Create makes a ticket in nt.Team, then reads it back and fails unless the
// title, status, project and labels are as asked and its criteria are still
// findable. Linear may reformat Markdown, so the description is judged by
// whether afm can still find the criteria, not byte for byte. An issue
// made but reading back otherwise is returned with the error, at least by
// its key.
func (c *Client) Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	input, err := c.createInput(ctx, nt)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("create %q: %w", nt.Title, err)
	}
	var out struct {
		IssueCreate struct {
			Success bool `json:"success"`
			Issue   struct {
				Identifier string `json:"identifier"`
			} `json:"issue"`
		} `json:"issueCreate"`
	}
	if err := c.do(ctx, createMutation, map[string]any{"input": input}, &out); err != nil {
		return tracker.Ticket{}, fmt.Errorf("create %q: %w", nt.Title, err)
	}
	if !out.IssueCreate.Success {
		return tracker.Ticket{}, fmt.Errorf("create %q: %w", nt.Title, errNoSuccess)
	}
	key := out.IssueCreate.Issue.Identifier
	got, err := c.getIssue(ctx, key)
	if err != nil {
		// Made, but not read: it exists all the same, so its key is kept.
		return tracker.Ticket{Key: key}, fmt.Errorf("create %q: read back: %w: %w", nt.Title, tracker.ErrReadBack, err)
	}
	if err := sameAsAsked(got, nt); err != nil {
		return got.Ticket, fmt.Errorf("create %q as %s: %w", nt.Title, key, err)
	}
	return got.Ticket, nil
}

// createInput resolves nt's team, project, status and label names to ids.
func (c *Client) createInput(ctx context.Context, nt tracker.NewTicket) (map[string]any, error) {
	var out struct {
		Teams struct {
			Nodes []struct {
				ID     string `json:"id"`
				States struct {
					Nodes []stateNode `json:"nodes"`
				} `json:"states"`
			} `json:"nodes"`
		} `json:"teams"`
		Projects struct {
			Nodes []struct {
				ID string `json:"id"`
			} `json:"nodes"`
		} `json:"projects"`
		IssueLabels struct {
			Nodes []labelNode `json:"nodes"`
		} `json:"issueLabels"`
	}
	labels := nt.Labels
	if labels == nil {
		labels = []string{}
	}
	vars := map[string]any{"team": nt.Team, "project": nt.Project, "labels": labels}
	if err := c.do(ctx, createLookupQuery, vars, &out); err != nil {
		return nil, err
	}
	if len(out.Teams.Nodes) != 1 {
		return nil, fmt.Errorf("no team %q", nt.Team)
	}
	team := out.Teams.Nodes[0]
	input := map[string]any{
		"teamId": team.ID, "title": nt.Title, "description": nt.Description, "priority": nt.Priority,
	}
	if nt.Project != "" {
		if len(out.Projects.Nodes) != 1 {
			return nil, fmt.Errorf("no project %q", nt.Project)
		}
		input["projectId"] = out.Projects.Nodes[0].ID
	}
	if nt.Status != "" {
		stateID, err := findState(team.States.Nodes, nt.Team, nt.Status)
		if err != nil {
			return nil, err
		}
		input["stateId"] = stateID
	}
	if len(nt.Labels) > 0 {
		ids, err := labelIDs(out.IssueLabels.Nodes, nt.Team, nt.Labels)
		if err != nil {
			return nil, err
		}
		input["labelIds"] = ids
	}
	if nt.Parent != "" {
		id, err := c.issueID(ctx, nt.Parent)
		if err != nil {
			return nil, fmt.Errorf("parent: %w", err)
		}
		input["parentId"] = id
	}
	return input, nil
}

// issueID is the Linear id of the issue key names.
func (c *Client) issueID(ctx context.Context, key string) (string, error) {
	var found struct {
		Issue *struct {
			ID string `json:"id"`
		} `json:"issue"`
	}
	if err := c.do(ctx, issueIDQuery, map[string]any{"id": key}, &found); err != nil {
		return "", fmt.Errorf("find %s: %w", key, err)
	}
	if found.Issue == nil {
		return "", fmt.Errorf("find %s: %w", key, ErrNotFound)
	}
	return found.Issue.ID, nil
}

type labelNode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Team *struct {
		Key string `json:"key"`
	} `json:"team"`
}

// labelIDs picks, for each name, the label in the team or in the whole
// workspace. Another team's label of the same name cannot go on this ticket.
func labelIDs(nodes []labelNode, team string, names []string) ([]string, error) {
	ids := make([]string, 0, len(names))
	for _, name := range names {
		i := slices.IndexFunc(nodes, func(l labelNode) bool {
			return l.Name == name && (l.Team == nil || l.Team.Key == team)
		})
		if i < 0 {
			return nil, fmt.Errorf("no label %q in team %s or the workspace", name, team)
		}
		ids = append(ids, nodes[i].ID)
	}
	return ids, nil
}

func sameAsAsked(got issue, nt tracker.NewTicket) error {
	var diff string
	switch {
	case got.Title != nt.Title:
		diff = fmt.Sprintf("title %q", got.Title)
	case nt.Status != "" && got.Status != nt.Status:
		diff = fmt.Sprintf("status %q", got.Status)
	case nt.Project != "" && got.project != nt.Project:
		diff = fmt.Sprintf("project %q", got.project)
	case nt.Parent != "" && got.Parent != nt.Parent:
		diff = fmt.Sprintf("parent %q", got.Parent)
	case tracker.HasCriteria(got.Description) != tracker.HasCriteria(nt.Description):
		diff = "criteria findable: " + fmt.Sprint(tracker.HasCriteria(got.Description))
	}
	for _, l := range nt.Labels {
		if diff == "" && !slices.Contains(got.Labels, l) {
			diff = fmt.Sprintf("labels %v", got.Labels)
		}
	}
	if diff != "" {
		return fmt.Errorf("read back %s: %w", diff, tracker.ErrReadBack)
	}
	return nil
}
