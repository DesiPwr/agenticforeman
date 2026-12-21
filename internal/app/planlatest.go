package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// withLatestProject is o, an afm plan --approve or --show that names no
// tracker project, with the tracker project of the newest plan waiting in
// its repo. A kept project need not name one, as its plans take their
// tickets' own project, so afm plan --approve --project "" on
// it found no plan. o is unchanged when it names a project, or
// when no plan waits in the repo, which the plan's own read then says.
func (b *backend) withLatestProject(ctx context.Context, o cli.PlanOptions) (cli.PlanOptions, error) {
	if o.Project != "" || o.GitHubRepo == "" || (o.Mode != cli.PlanApprove && o.Mode != cli.PlanShow) {
		return o, nil
	}
	planned, err := b.st.ListRuns(ctx, store.RunPlanned)
	if err != nil {
		return o, err //nolint:wrapcheck // the store says what it was doing
	}
	// Each epic's latest waiting plan is found as approving finds it, so a
	// plan in any of a run's repos counts; the newest of them is taken. A
	// plan with no epic, whose tickets sit in several tracker projects, is
	// one of them too, so an older plan of an epic is not taken in its
	// place.
	var latest store.Run
	seen := map[string]bool{}
	for _, r := range planned {
		if seen[r.Epic] {
			continue
		}
		seen[r.Epic] = true
		got, err := b.st.LatestPlannedRun(ctx, r.Epic, o.GitHubRepo)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return o, fmt.Errorf("find the plan waiting in %s: %w", o.GitHubRepo, err)
		}
		if got.ID > latest.ID {
			latest = got
		}
	}
	o.Project = latest.Epic
	return o, nil
}
