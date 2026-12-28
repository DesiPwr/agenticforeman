package linear

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const issueIDQuery = `query IssueID($id: String!) { issue(id: $id) { id } }`

const commentMutation = `mutation CreateComment($issueId: String!, $body: String!) {
  commentCreate(input: {issueId: $issueId, body: $body}) { success comment { id } }
}`

const commentQuery = `query CommentBody($id: String!) {
  comment(id: $id) { body issue { identifier } }
}`

// Comment adds a Markdown comment to a ticket, then reads it back and fails
// unless it is on that ticket with that body.
func (c *Client) Comment(ctx context.Context, key, body string) error {
	var found struct {
		Issue *struct {
			ID string `json:"id"`
		} `json:"issue"`
	}
	if err := c.do(ctx, issueIDQuery, map[string]any{"id": key}, &found); err != nil {
		return fmt.Errorf("comment on %s: %w", key, err)
	}
	if found.Issue == nil {
		return fmt.Errorf("comment on %s: %w", key, ErrNotFound)
	}
	var out struct {
		CommentCreate struct {
			Success bool `json:"success"`
			Comment struct {
				ID string `json:"id"`
			} `json:"comment"`
		} `json:"commentCreate"`
	}
	vars := map[string]any{"issueId": found.Issue.ID, "body": body}
	if err := c.do(ctx, commentMutation, vars, &out); err != nil {
		return fmt.Errorf("comment on %s: %w", key, err)
	}
	if !out.CommentCreate.Success {
		return fmt.Errorf("comment on %s: %w", key, errNoSuccess)
	}
	return c.checkComment(ctx, out.CommentCreate.Comment.ID, key, body)
}

const commentsQuery = `query IssueComments($id: String!) {
  issue(id: $id) { comments(first: 250) { nodes { body createdAt user { name } } } }
}`

type commentNode struct {
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
	User      *struct {
		Name string `json:"name"`
	} `json:"user"`
}

// Comments reads a ticket's comments, oldest first, with who wrote each.
// A comment from an integration has no user, so no author.
func (c *Client) Comments(ctx context.Context, key string) ([]tracker.Comment, error) {
	var out struct {
		Issue *struct {
			Comments struct {
				Nodes []commentNode `json:"nodes"`
			} `json:"comments"`
		} `json:"issue"`
	}
	if err := c.do(ctx, commentsQuery, map[string]any{"id": key}, &out); err != nil {
		return nil, fmt.Errorf("comments on %s: %w", key, err)
	}
	if out.Issue == nil {
		return nil, fmt.Errorf("comments on %s: %w", key, ErrNotFound)
	}
	nodes := out.Issue.Comments.Nodes
	slices.SortStableFunc(nodes, func(a, b commentNode) int { return a.CreatedAt.Compare(b.CreatedAt) })
	cs := make([]tracker.Comment, 0, len(nodes))
	for _, n := range nodes {
		cm := tracker.Comment{Body: n.Body, At: n.CreatedAt}
		if n.User != nil {
			cm.Author = n.User.Name
		}
		cs = append(cs, cm)
	}
	return cs, nil
}

func (c *Client) checkComment(ctx context.Context, id, key, body string) error {
	var out struct {
		Comment struct {
			Body  string `json:"body"`
			Issue struct {
				Identifier string `json:"identifier"`
			} `json:"issue"`
		} `json:"comment"`
	}
	if err := c.do(ctx, commentQuery, map[string]any{"id": id}, &out); err != nil {
		return fmt.Errorf("comment on %s: read back: %w", key, err)
	}
	// Linear may trim the body's ends; anything else is a different comment.
	if out.Comment.Issue.Identifier != key || strings.TrimSpace(out.Comment.Body) != strings.TrimSpace(body) {
		return fmt.Errorf("comment on %s: found it on %q with another body: %w",
			key, out.Comment.Issue.Identifier, tracker.ErrReadBack)
	}
	return nil
}
