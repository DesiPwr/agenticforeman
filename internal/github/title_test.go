package github

import (
	"context"
	"slices"
	"testing"
)

func TestEditTitle(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	if err := c.EditTitle(context.Background(), 7, "test(orbit): XY-4166 Fix it"); err != nil {
		t.Fatal(err)
	}
	want := []string{"pr", "edit", "7", "--repo", "o/r", "--title", "test(orbit): XY-4166 Fix it"}
	if got := calls(t, dir); len(got) != 1 || !slices.Equal(got[0].Args, want) {
		t.Errorf("calls = %+v, want %q", got, want)
	}
	put(t, dir, "edit-fail", "")
	if err := c.EditTitle(context.Background(), 7, "x"); err == nil {
		t.Error("EditTitle on a failing gh: want an error")
	}
}

// A pull request's description goes through stdin, so a long one never
// meets the command line's limits.
func TestEditBody(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	body := "## Summary\n\nDone.\n\n## Tickets to file\n\n- XY-4100\n"
	if err := c.EditBody(context.Background(), 7, body); err != nil {
		t.Fatal(err)
	}
	want := []string{"pr", "edit", "7", "--repo", "o/r", "--body-file", "-"}
	if got := calls(t, dir); len(got) != 1 || !slices.Equal(got[0].Args, want) || got[0].Stdin != body {
		t.Errorf("calls = %+v, want %q with the body on stdin", got, want)
	}
	put(t, dir, "edit-fail", "")
	if err := c.EditBody(context.Background(), 7, "x"); err == nil {
		t.Error("EditBody on a failing gh: want an error")
	}
}

func TestPullCommits(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-repos_o_r_pulls_7_commits_per_page_100.http",
		ok(`[{"commit":{"message":"test(orbit): pin the clock\n\nwhy"}},{"commit":{"message":"test(utils): seed it"}}]`))
	got, err := c.PullCommits(context.Background(), 7)
	if want := []string{"test(orbit): pin the clock", "test(utils): seed it"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("PullCommits = %q, %v; want %q", got, err, want)
	}
	if _, err := c.PullCommits(context.Background(), 9); err == nil {
		t.Error("PullCommits of a missing pull request: want an error")
	}
}
