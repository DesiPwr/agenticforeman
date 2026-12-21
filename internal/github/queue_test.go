package github

import (
	"context"
	"testing"
)

func TestMergeQueue(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-repos_o_r_rules_branches_main.http",
		ok(`[{"type":"pull_request","parameters":{}},{"type":"merge_queue","parameters":{"merge_method":"SQUASH"}}]`))
	put(t, dir, "api-GET-repos_o_r_rules_branches_dev.http", ok(`[{"type":"pull_request","parameters":{}}]`))
	ctx := context.Background()
	tests := []struct {
		branch string
		want   bool
	}{{"main", true}, {"dev", false}, {"gone", false}}
	for _, tt := range tests {
		got, err := c.MergeQueue(ctx, tt.branch)
		if err != nil || got != tt.want {
			t.Errorf("MergeQueue(%s) = %v, %v; want %v", tt.branch, got, err, tt.want)
		}
	}
	if _, err := c.MergeQueue(ctx, "a b"); err == nil {
		t.Error("MergeQueue took a name that is not a branch name")
	}
}

// A branch whose rules require status checks to pass on an up-to-date head
// has strict checks; one whose rules do not, or that has no rules, has not.
func TestStrictChecks(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-repos_o_r_rules_branches_main.http",
		ok(`[{"type":"pull_request","parameters":{}},{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true}}]`))
	put(t, dir, "api-GET-repos_o_r_rules_branches_staging.http",
		ok(`[{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":false}}]`))
	put(t, dir, "api-GET-repos_o_r_rules_branches_dev.http", ok(`[{"type":"pull_request","parameters":{}}]`))
	ctx := context.Background()
	tests := []struct {
		branch string
		want   bool
	}{{"main", true}, {"staging", false}, {"dev", false}, {"gone", false}}
	for _, tt := range tests {
		got, err := c.StrictChecks(ctx, tt.branch)
		if err != nil || got != tt.want {
			t.Errorf("StrictChecks(%s) = %v, %v; want %v", tt.branch, got, err, tt.want)
		}
	}
	if _, err := c.StrictChecks(ctx, "a b"); err == nil {
		t.Error("StrictChecks took a name that is not a branch name")
	}
}
