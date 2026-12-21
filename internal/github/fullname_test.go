package github

import (
	"context"
	"testing"
)

// FullName is the repository's owner/name as GitHub spells it, whatever
// case afm was told it in.
func TestFullNameIsGitHubsSpelling(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-repos_o_r.http", ok(`{"full_name":"O/R"}`))
	got, err := c.FullName(context.Background())
	if err != nil || got != "O/R" {
		t.Errorf("FullName = %q, %v; want O/R", got, err)
	}
}

// A repository GitHub answers without a name is an error, never "".
func TestFullNameRefusesAnEmptyAnswer(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-repos_o_r.http", ok(`{}`))
	if got, err := c.FullName(context.Background()); err == nil {
		t.Errorf("FullName = %q, want an error", got)
	}
}
