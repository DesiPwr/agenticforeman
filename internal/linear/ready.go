package linear

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const readyQuery = `query ReadyIssues($team: String!, $project: String!, $state: String!, $after: String) {
  issues(first: 50, after: $after, filter: {
    team: {key: {eq: $team}}, project: {name: {eq: $project}}, state: {name: {eq: $state}}
  }) {
    nodes {
      id identifier title url description priority prioritySortOrder number
      inverseRelations(first: 50) {
        nodes { type issue { identifier state { type name } } }
        pageInfo { hasNextPage }
      }
    }
    pageInfo { hasNextPage endCursor }
  }
}`

type issueNode struct {
	ID                string  `json:"id"`
	Identifier        string  `json:"identifier"`
	Title             string  `json:"title"`
	URL               string  `json:"url"`
	Description       *string `json:"description"`
	Priority          float64 `json:"priority"`
	PrioritySortOrder float64 `json:"prioritySortOrder"`
	Number            float64 `json:"number"`
	InverseRelations  struct {
		Nodes []struct {
			Type  string `json:"type"`
			Issue struct {
				Identifier string `json:"identifier"`
				State      struct {
					Type string `json:"type"`
					Name string `json:"name"`
				} `json:"state"`
			} `json:"issue"`
		} `json:"nodes"`
		PageInfo struct {
			HasNextPage bool `json:"hasNextPage"`
		} `json:"pageInfo"`
	} `json:"inverseRelations"`
}

// ListReady fetches every ticket matching q and sorts it into a ReadySet. A
// ticket is ready when it has criteria and every ticket blocking it is in a
// completed state, or closed without its work done. A keyed query
// reads only the picked tickets.
func (c *Client) ListReady(ctx context.Context, q tracker.Query) (tracker.ReadySet, error) {
	if q.Keyed() {
		return c.listKeys(ctx, q)
	}
	var candidates []candidate
	var after *string
	for {
		var out struct {
			Issues struct {
				Nodes    []issueNode `json:"nodes"`
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
			} `json:"issues"`
		}
		vars := map[string]any{"team": q.Team, "project": q.Project, "state": q.State, "after": after}
		if err := c.do(ctx, readyQuery, vars, &out); err != nil {
			return tracker.ReadySet{}, fmt.Errorf("list %s tickets in %s: %w", q.State, q.Project, err)
		}
		for _, n := range out.Issues.Nodes {
			cand, err := toCandidate(n, c.closed)
			if err != nil {
				return tracker.ReadySet{}, fmt.Errorf("list %s tickets in %s: %w", q.State, q.Project, err)
			}
			candidates = append(candidates, cand)
		}
		if !out.Issues.PageInfo.HasNextPage {
			break
		}
		cursor := out.Issues.PageInfo.EndCursor
		after = &cursor
	}
	return classify(candidates), nil
}

func toCandidate(n issueNode, closed []string) (candidate, error) {
	// A partial blocker list could make a blocked ticket look ready.
	if n.InverseRelations.PageInfo.HasNextPage {
		return candidate{}, fmt.Errorf("%s has more relations than afm reads in one page", n.Identifier)
	}
	desc := ""
	if n.Description != nil {
		desc = *n.Description
	}
	cand := candidate{
		Ticket: tracker.Ticket{
			ID: n.ID, Key: n.Identifier, Title: n.Title, URL: n.URL,
			Description: desc, Priority: int(n.Priority),
		},
		sortOrder: n.PrioritySortOrder,
		number:    n.Number,
	}
	for _, r := range n.InverseRelations.Nodes {
		if r.Type != string(tracker.LinkBlocks) {
			continue
		}
		cand.blockers = append(cand.blockers, tracker.Blocker{
			Key:    r.Issue.Identifier,
			Done:   r.Issue.State.Type == "completed",
			Closed: r.Issue.State.Type == "canceled" || slices.Contains(closed, r.Issue.State.Name),
		})
	}
	return cand, nil
}

// candidate is a ticket with what is needed to order and judge it.
type candidate struct {
	tracker.Ticket
	sortOrder float64
	number    float64
	blockers  []tracker.Blocker
}

// classify orders candidates as Linear's priority view does (urgent first, no
// priority last, then Linear's manual order, then ticket number), then leaves
// the ready, blocked and held split to the rule every tracker shares.
func classify(cs []candidate) tracker.ReadySet {
	sorted := append([]candidate(nil), cs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if ra, rb := priorityRank(a.Priority), priorityRank(b.Priority); ra != rb {
			return ra < rb
		}
		if a.sortOrder != b.sortOrder {
			return a.sortOrder < b.sortOrder
		}
		return a.number < b.number
	})
	ordered := make([]tracker.Candidate, len(sorted))
	for i, c := range sorted {
		ordered[i] = tracker.Candidate{Ticket: c.Ticket, Blockers: c.blockers}
	}
	return tracker.Classify(ordered)
}

// priorityRank puts "no priority" (0) after low (4).
func priorityRank(p int) int {
	if p == 0 {
		return 5
	}
	return p
}
