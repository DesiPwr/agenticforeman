package linear

import (
	"context"
	"fmt"
)

const teamStatesQuery = `query TeamStates($team: String!) {
  teams(first: 1, filter: {key: {eq: $team}}) { nodes { states(first: 250) { nodes { name } } } }
}`

// Statuses lists the workflow states of the team keyed team.
func (c *Client) Statuses(ctx context.Context, team string) ([]string, error) {
	var out struct {
		Teams struct {
			Nodes []struct {
				States struct {
					Nodes []stateNode `json:"nodes"`
				} `json:"states"`
			} `json:"nodes"`
		} `json:"teams"`
	}
	if err := c.do(ctx, teamStatesQuery, map[string]any{"team": team}, &out); err != nil {
		return nil, fmt.Errorf("list team %s statuses: %w", team, err)
	}
	if len(out.Teams.Nodes) == 0 {
		return nil, fmt.Errorf("list team %s statuses: no such team: %w", team, ErrNotFound)
	}
	var names []string
	for _, s := range out.Teams.Nodes[0].States.Nodes {
		names = append(names, s.Name)
	}
	return names, nil
}
