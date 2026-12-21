package github

import (
	"context"
	"fmt"
)

// FullName is the repository's owner/name as GitHub spells it. GitHub
// finds a repository whatever the case it is asked in, so afm keeps this
// spelling rather than the one it was told.
func (c *Client) FullName(ctx context.Context) (string, error) {
	var v struct {
		FullName string `json:"full_name"`
	}
	if _, err := c.getJSON(ctx, "repos/"+c.repo, &v); err != nil {
		return "", fmt.Errorf("name of %s: %w", c.repo, err)
	}
	if v.FullName == "" {
		return "", fmt.Errorf("name of %s: GitHub answered none", c.repo)
	}
	return v.FullName, nil
}
