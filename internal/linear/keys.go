package linear

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// pageSize is how many tickets one batched read asks for. Each brings up
// to 50 relations, and Linear limits a query's complexity, so a page is
// the size ReadyIssues already asks for.
const pageSize = 50

const pickedFields = `id identifier title url description priority prioritySortOrder number
    state { name } project { name }
    inverseRelations(first: 50) {
      nodes { type issue { identifier state { type name } } }
      pageInfo { hasNextPage }
    }`

const pickedQuery = `query PickedIssue($id: String!) {
  issue(id: $id) { ` + pickedFields + ` }
}`

// pickedBatchQuery reads picked tickets by team key and number, which is
// as close as Linear's filter comes to a list of keys: it can match more
// than the keys, so the answer is filtered again.
const pickedBatchQuery = `query PickedIssues($teams: [String!]!, $numbers: [Float!]!, $after: String) {
  issues(first: 50, after: $after, filter: {team: {key: {in: $teams}}, number: {in: $numbers}}) {
    nodes { ` + pickedFields + ` }
    pageInfo { hasNextPage endCursor }
  }
}`

// pickedNode is a picked ticket as Linear sends it: a listed one, with the
// status and project a keyed list is judged and named by.
type pickedNode struct {
	issueNode
	State struct {
		Name string `json:"name"`
	} `json:"state"`
	Project *struct {
		Name string `json:"name"`
	} `json:"project"`
}

// listKeys reads the picked tickets, in any team or project, and sorts them
// with the rule every tracker shares. They are read in batches, a call
// for every pageSize tickets rather than one each; a key the batch does
// not find, as one moved to another team, is read on its own. A key Linear
// does not know is left out; any other failure fails the list, as a
// missing blocker could.
func (c *Client) listKeys(ctx context.Context, q tracker.Query) (tracker.ReadySet, error) {
	found, err := c.readPicked(ctx, q.Keys)
	if err != nil {
		return tracker.ReadySet{}, err
	}
	var cands []tracker.Candidate
	for _, key := range q.Keys {
		n, ok := found[strings.ToUpper(key)]
		if !ok {
			if n, ok, err = c.readOne(ctx, key); err != nil {
				return tracker.ReadySet{}, err
			}
			if !ok {
				continue
			}
		}
		cand, err := picked(n, c.closed)
		if err != nil {
			return tracker.ReadySet{}, fmt.Errorf("list picked ticket %s: %w", key, err)
		}
		cands = append(cands, cand)
	}
	return tracker.ClassifyKeys(q.Keys, q.State, cands), nil
}

// readPicked reads keys in batches, keyed by identifier.
func (c *Client) readPicked(ctx context.Context, keys []string) (map[string]pickedNode, error) {
	found := map[string]pickedNode{}
	teams, numbers := pickedKeys(keys)
	if len(teams) == 0 {
		return found, nil
	}
	want := map[string]bool{}
	for _, k := range keys {
		want[strings.ToUpper(k)] = true
	}
	var after *string
	for {
		var out struct {
			Issues struct {
				Nodes    []pickedNode `json:"nodes"`
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
			} `json:"issues"`
		}
		vars := map[string]any{"teams": teams, "numbers": numbers, "after": after}
		if err := c.do(ctx, pickedBatchQuery, vars, &out); err != nil {
			return nil, fmt.Errorf("list %d picked tickets: %w", len(keys), err)
		}
		for _, n := range out.Issues.Nodes {
			if want[n.Identifier] {
				found[n.Identifier] = n
			}
		}
		if !out.Issues.PageInfo.HasNextPage {
			return found, nil
		}
		cursor := out.Issues.PageInfo.EndCursor
		after = &cursor
	}
}

// readOne reads one picked ticket, false when Linear does not know it.
func (c *Client) readOne(ctx context.Context, key string) (pickedNode, bool, error) {
	var out struct {
		Issue *pickedNode `json:"issue"`
	}
	err := c.do(ctx, pickedQuery, map[string]any{"id": key}, &out)
	if errors.Is(err, ErrNotFound) || (err == nil && out.Issue == nil) {
		return pickedNode{}, false, nil
	}
	if err != nil {
		return pickedNode{}, false, fmt.Errorf("list picked ticket %s: %w", key, err)
	}
	return *out.Issue, true, nil
}

func picked(n pickedNode, closed []string) (tracker.Candidate, error) {
	cand, err := toCandidate(n.issueNode, closed)
	if err != nil {
		return tracker.Candidate{}, err
	}
	t := cand.Ticket
	t.Status = n.State.Name
	if n.Project != nil {
		t.Project = n.Project.Name
	}
	return tracker.Candidate{Ticket: t, Blockers: cand.blockers}, nil
}

// pickedKeys is the team keys and numbers of keys shaped TEAM-123, each
// once in the order first seen. Others cannot be batched and are read on
// their own.
func pickedKeys(keys []string) (teams []string, numbers []int) {
	for _, k := range keys {
		team, num, ok := strings.Cut(strings.ToUpper(k), "-")
		n, err := strconv.Atoi(num)
		if !ok || team == "" || err != nil {
			continue
		}
		if !slices.Contains(teams, team) {
			teams = append(teams, team)
		}
		if !slices.Contains(numbers, n) {
			numbers = append(numbers, n)
		}
	}
	return teams, numbers
}
