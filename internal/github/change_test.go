package github

import (
	"context"
	"slices"
	"testing"
)

// a pushed branch's change is read from GitHub as a pull
// request's is, its commits' subjects and its files, so a worker's pull
// request is titled from it. A merge commit is git's, not the builder's.
func TestBranchChange(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-repos_o_r_compare_main...h1_per_page_100.http", ok(`{
		"commits":[
			{"commit":{"message":"feat(orbit): look up the parcel\n\nwhy"},"parents":[{"sha":"a"}]},
			{"commit":{"message":"Merge branch 'main'"},"parents":[{"sha":"a"},{"sha":"b"}]},
			{"commit":{"message":"test(orbit): pin the clock"},"parents":[{"sha":"c"}]}],
		"files":[{"filename":"orbit/lookup.go"},{"filename":"orbit/lookup_test.go"}]}`))
	commits, files, err := c.BranchChange(context.Background(), "main", "h1")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"feat(orbit): look up the parcel", "test(orbit): pin the clock"}; !slices.Equal(commits, want) {
		t.Errorf("commits = %q; want %q", commits, want)
	}
	if want := []string{"orbit/lookup.go", "orbit/lookup_test.go"}; !slices.Equal(files, want) {
		t.Errorf("files = %q; want %q", files, want)
	}
	if _, _, err := c.BranchChange(context.Background(), "main", "h9"); err == nil {
		t.Error("BranchChange of a missing commit: want an error")
	}
}
