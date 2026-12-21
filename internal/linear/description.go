package linear

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const setDescriptionMutation = `mutation SetIssueDescription($id: String!, $description: String!) {
  issueUpdate(id: $id, input: {description: $description}) { success }
}`

const descriptionQuery = `query IssueDescription($id: String!) { issue(id: $id) { id description } }`

// SetDescription replaces a ticket's description, then reads it back and
// fails unless it matches.
func (c *Client) SetDescription(ctx context.Context, key, desc string) error {
	var found struct {
		Issue *struct {
			ID string `json:"id"`
		} `json:"issue"`
	}
	if err := c.do(ctx, issueIDQuery, map[string]any{"id": key}, &found); err != nil {
		return fmt.Errorf("set the description of %s: %w", key, err)
	}
	if found.Issue == nil {
		return fmt.Errorf("set the description of %s: %w", key, ErrNotFound)
	}
	var out struct {
		IssueUpdate struct {
			Success bool `json:"success"`
		} `json:"issueUpdate"`
	}
	if err := c.do(ctx, setDescriptionMutation, map[string]any{"id": found.Issue.ID, "description": desc}, &out); err != nil {
		return fmt.Errorf("set the description of %s: %w", key, err)
	}
	if !out.IssueUpdate.Success {
		return fmt.Errorf("set the description of %s: %w", key, errNoSuccess)
	}
	var back struct {
		Issue *struct {
			Description *string `json:"description"`
		} `json:"issue"`
	}
	if err := c.do(ctx, descriptionQuery, map[string]any{"id": found.Issue.ID}, &back); err != nil {
		return fmt.Errorf("set the description of %s: read back: %w", key, err)
	}
	// Linear may trim the ends, as it does a comment's.
	if back.Issue == nil || back.Issue.Description == nil || strings.TrimSpace(*back.Issue.Description) != strings.TrimSpace(desc) {
		return fmt.Errorf("set the description of %s: %w", key, tracker.ErrReadBack)
	}
	return nil
}

// EditCriteria edits the Acceptance criteria section of a ticket's
// description, keeping the rest, and reads it back.
func (c *Client) EditCriteria(ctx context.Context, key string, e tracker.CriteriaEdit) error {
	return tracker.EditDescriptionCriteria(ctx, c, key, e)
}
