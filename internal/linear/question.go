package linear

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const findQuestionQuery = `query FindQuestion($team: String!, $marker: String!) {
  issues(first: 50, filter: {team: {key: {eq: $team}}, description: {contains: $marker},
    state: {type: {nin: ["completed", "canceled"]}}}) {
    nodes { identifier description project { name } }
  }
}`

// FindQuestion is an open issue in q's team, and its project when set,
// whose description has marker's line. Linear matches the text anywhere,
// so each issue it returns is checked for the whole line.
func (c *Client) FindQuestion(ctx context.Context, q tracker.Query, marker string) (tracker.Ticket, error) {
	var out struct {
		Issues struct {
			Nodes []struct {
				Identifier  string  `json:"identifier"`
				Description *string `json:"description"`
				Project     *struct {
					Name string `json:"name"`
				} `json:"project"`
			} `json:"nodes"`
		} `json:"issues"`
	}
	line := tracker.MarkerLine(marker)
	if err := c.do(ctx, findQuestionQuery, map[string]any{"team": q.Team, "marker": line}, &out); err != nil {
		return tracker.Ticket{}, fmt.Errorf("find question %s: %w", marker, err)
	}
	for _, n := range out.Issues.Nodes {
		if q.Project != "" && (n.Project == nil || n.Project.Name != q.Project) {
			continue
		}
		if n.Description == nil || !slices.Contains(strings.Split(*n.Description, "\n"), line) {
			continue
		}
		t, err := c.Get(ctx, n.Identifier)
		if err != nil {
			return tracker.Ticket{}, fmt.Errorf("find question %s: %w", marker, err)
		}
		return t, nil
	}
	return tracker.Ticket{}, fmt.Errorf("find question %s: %w", marker, tracker.ErrNotFound)
}
