package app

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
)

// A plan approved or shown with no tracker project is the newest waiting
// in its repo; a project named, a plan being made, or a repo with no plan
// waiting leave the options as they are.
func TestWithLatestProjectFindsTheNewestPlanInTheRepo(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	plannedRun(t, f.st, "Older", plan.Ticket{Key: "DEV-50"})
	plannedRun(t, f.st, "Newer", plan.Ticket{Key: "DEV-51"})
	for _, tt := range []struct {
		name string
		o    cli.PlanOptions
		want string
	}{
		{"approve", cli.PlanOptions{Mode: cli.PlanApprove, GitHubRepo: "o/r"}, "Newer"},
		{"show", cli.PlanOptions{Mode: cli.PlanShow, GitHubRepo: "o/r"}, "Newer"},
		{"a project named", cli.PlanOptions{Mode: cli.PlanApprove, Project: "Older", GitHubRepo: "o/r"}, "Older"},
		{"making a plan", cli.PlanOptions{Mode: cli.PlanMake, GitHubRepo: "o/r"}, ""},
		{"no plan in the repo", cli.PlanOptions{Mode: cli.PlanApprove, GitHubRepo: "o/none"}, ""},
	} {
		got, err := f.b.withLatestProject(context.Background(), tt.o)
		if err != nil || got.Project != tt.want {
			t.Errorf("%s: project = %q, %v; want %q", tt.name, got.Project, err, tt.want)
		}
	}
}
