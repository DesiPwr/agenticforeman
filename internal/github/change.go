package github

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// BranchChange is the change commit head makes on base, as a pull request
// from it would: the subjects of its commits, oldest first and merges left
// out as git's own, and the files it changes. GitHub lists at most 250
// commits and 300 files in one comparison; a ticket's branch has far
// fewer. A worker's pull request is titled from it before it is opened.
func (c *Client) BranchChange(ctx context.Context, base, head string) (commits, files []string, err error) {
	var v struct {
		Commits []struct {
			Commit struct {
				Message string `json:"message"`
			} `json:"commit"`
			Parents []struct{} `json:"parents"`
		} `json:"commits"`
		Files []struct {
			Filename string `json:"filename"`
		} `json:"files"`
	}
	path := fmt.Sprintf("repos/%s/compare/%s...%s?per_page=100", c.repo, url.PathEscape(base), url.PathEscape(head))
	if _, err := c.getJSON(ctx, path, &v); err != nil {
		return nil, nil, fmt.Errorf("compare %s with %s: %w", head, base, err)
	}
	for _, cm := range v.Commits {
		if len(cm.Parents) > 1 {
			continue
		}
		subject, _, _ := strings.Cut(cm.Commit.Message, "\n")
		commits = append(commits, subject)
	}
	for _, f := range v.Files {
		files = append(files, f.Filename)
	}
	return commits, files, nil
}
