package linear

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const issueStatesQuery = `query IssueStates($id: String!) {
  issue(id: $id) { id state { name } team { states(first: 250) { nodes { id name } } } }
}`

const moveMutation = `mutation MoveIssue($id: String!, $stateId: String!) {
  issueUpdate(id: $id, input: {stateId: $stateId}) { success issue { state { name } } }
}`

type stateNode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// MoveTo moves a ticket to the state named target in its team, and fails
// unless the state the move's answer carries matches, which spares a
// separate read back. States are chosen by the name of
// the state they land in, never by a transition's name.
func (c *Client) MoveTo(ctx context.Context, key, target string) error {
	var out struct {
		Issue *struct {
			ID    string `json:"id"`
			State struct {
				Name string `json:"name"`
			} `json:"state"`
			Team struct {
				States struct {
					Nodes []stateNode `json:"nodes"`
				} `json:"states"`
			} `json:"team"`
		} `json:"issue"`
	}
	if err := c.do(ctx, issueStatesQuery, map[string]any{"id": key}, &out); err != nil {
		return fmt.Errorf("move %s to %s: %w", key, target, err)
	}
	if out.Issue == nil {
		return fmt.Errorf("move %s to %s: %w", key, target, ErrNotFound)
	}
	if out.Issue.State.Name == target {
		return nil
	}
	stateID, err := findState(out.Issue.Team.States.Nodes, key, target)
	if err != nil {
		return fmt.Errorf("move %s: %w", key, err)
	}

	var moved struct {
		IssueUpdate struct {
			Success bool `json:"success"`
			Issue   *struct {
				State struct {
					Name string `json:"name"`
				} `json:"state"`
			} `json:"issue"`
		} `json:"issueUpdate"`
	}
	if err := c.do(ctx, moveMutation, map[string]any{"id": out.Issue.ID, "stateId": stateID}, &moved); err != nil {
		return fmt.Errorf("move %s to %s: %w", key, target, err)
	}
	if !moved.IssueUpdate.Success {
		return fmt.Errorf("move %s to %s: %w", key, target, errNoSuccess)
	}
	// The move's answer is the ticket as it left it, so it is the read back.
	got := ""
	if moved.IssueUpdate.Issue != nil {
		got = moved.IssueUpdate.Issue.State.Name
	}
	if got != target {
		return fmt.Errorf("move %s to %s: read back %q, want %q: %w", key, target, got, target, tracker.ErrReadBack)
	}
	return nil
}

func findState(states []stateNode, key, target string) (string, error) {
	names := make([]string, len(states))
	for i, s := range states {
		if s.Name == target {
			return s.ID, nil
		}
		names[i] = s.Name
	}
	return "", fmt.Errorf("no state %q in %s's team (have: %s)", target, key, strings.Join(names, ", "))
}
