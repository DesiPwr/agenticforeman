package linear

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const linkIDsQuery = `query LinkIDs($from: String!, $to: String!) {
  from: issue(id: $from) { id }
  to: issue(id: $to) { id }
}`

const relationsQuery = `query IssueRelations($id: String!) {
  issue(id: $id) {
    relations(first: 250) { nodes { type relatedIssue { identifier } } pageInfo { hasNextPage } }
    inverseRelations(first: 250) { nodes { type issue { identifier } } pageInfo { hasNextPage } }
  }
}`

const relationMutation = `mutation CreateRelation($input: IssueRelationCreateInput!) {
  issueRelationCreate(input: $input) { success }
}`

// Link records that from relates to to as kind says (from blocks to, or the
// two are related), then reads from's relations back and fails unless the
// link is there. A link that already exists is left as it is.
func (c *Client) Link(ctx context.Context, from, to string, kind tracker.LinkKind) error {
	var ids struct {
		From *struct {
			ID string `json:"id"`
		} `json:"from"`
		To *struct {
			ID string `json:"id"`
		} `json:"to"`
	}
	if err := c.do(ctx, linkIDsQuery, map[string]any{"from": from, "to": to}, &ids); err != nil {
		return fmt.Errorf("link %s %s %s: %w", from, kind, to, err)
	}
	if ids.From == nil || ids.To == nil {
		return fmt.Errorf("link %s %s %s: %w", from, kind, to, ErrNotFound)
	}
	there, err := c.hasRelation(ctx, ids.From.ID, to, kind)
	if err != nil || there {
		return wrapLink(err, from, to, kind)
	}

	var out struct {
		IssueRelationCreate struct {
			Success bool `json:"success"`
		} `json:"issueRelationCreate"`
	}
	input := map[string]any{"issueId": ids.From.ID, "relatedIssueId": ids.To.ID, "type": string(kind)}
	if err := c.do(ctx, relationMutation, map[string]any{"input": input}, &out); err != nil {
		return wrapLink(err, from, to, kind)
	}
	if !out.IssueRelationCreate.Success {
		return wrapLink(errNoSuccess, from, to, kind)
	}
	there, err = c.hasRelation(ctx, ids.From.ID, to, kind)
	if err != nil {
		return wrapLink(fmt.Errorf("read back: %w", err), from, to, kind)
	}
	if !there {
		return wrapLink(fmt.Errorf("read back finds no link: %w", tracker.ErrReadBack), from, to, kind)
	}
	return nil
}

func wrapLink(err error, from, to string, kind tracker.LinkKind) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("link %s %s %s: %w", from, kind, to, err)
}

type relationNode struct {
	Type  string `json:"type"`
	Issue struct {
		Identifier string `json:"identifier"`
	} `json:"issue"`
	RelatedIssue struct {
		Identifier string `json:"identifier"`
	} `json:"relatedIssue"`
}

type relationPage struct {
	Nodes    []relationNode `json:"nodes"`
	PageInfo struct {
		HasNextPage bool `json:"hasNextPage"`
	} `json:"pageInfo"`
}

// hasRelation reports whether issue id has a relation of kind to the ticket
// keyed to. Linear keeps a relation on the ticket it was made from; the other
// ticket sees it as an inverse relation. Related runs both ways, so one made
// from to's side counts; "to blocks from" is a different link, so it does not.
func (c *Client) hasRelation(ctx context.Context, id, to string, kind tracker.LinkKind) (bool, error) {
	var out struct {
		Issue struct {
			Relations        relationPage `json:"relations"`
			InverseRelations relationPage `json:"inverseRelations"`
		} `json:"issue"`
	}
	if err := c.do(ctx, relationsQuery, map[string]any{"id": id}, &out); err != nil {
		return false, err
	}
	// A partial list could miss the link and add a duplicate.
	if out.Issue.Relations.PageInfo.HasNextPage || out.Issue.InverseRelations.PageInfo.HasNextPage {
		return false, fmt.Errorf("ticket has more relations than afm reads in one page")
	}
	for _, r := range out.Issue.Relations.Nodes {
		if r.Type == string(kind) && r.RelatedIssue.Identifier == to {
			return true, nil
		}
	}
	if kind != tracker.LinkRelates {
		return false, nil
	}
	for _, r := range out.Issue.InverseRelations.Nodes {
		if r.Type == string(kind) && r.Issue.Identifier == to {
			return true, nil
		}
	}
	return false, nil
}
