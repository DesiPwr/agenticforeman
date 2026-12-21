package app

import (
	"context"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/cli"
)

// EventProjectTaken is recorded, with subject "run", when a run an older
// afm kept without its project name continues as the one project kept for
// its repo. Its body is the project's name.
const EventProjectTaken = "project_taken"

// withRepoProject is o named as the one project kept for its repo when it
// names none, so the run takes that project's settings live (runTuner) and
// on continue (withCurrentChecks, withCurrentCheckTimeout), as a run
// started with --use does. A plan approved with --project "" was kept
// without the name, and its run took none of them. With no
// project, or two, keeping the repo, o is left as it is: afm cannot tell
// which is meant, and the CLI refuses such a start without --use.
func (b *backend) withRepoProject(ctx context.Context, o cli.RunOptions) (cli.RunOptions, error) {
	if o.ProjectName != "" || strings.TrimSpace(o.GitHubRepo) == "" {
		return o, nil
	}
	ps, err := b.Projects(ctx)
	if err != nil {
		return o, err
	}
	var found []string
	for _, p := range ps {
		if strings.EqualFold(strings.TrimSpace(p.Options.GitHubRepo), strings.TrimSpace(o.GitHubRepo)) {
			found = append(found, p.Name)
		}
	}
	if len(found) == 1 {
		o.ProjectName = found[0]
	}
	return o, nil
}

// withTakenProject is o, about to continue run id, named as the one
// project kept for its repo when an older afm kept it without one. The
// change is recorded on the run; once kept with the run's options it is
// not made, nor recorded, again. A project list that cannot be read leaves
// o as it was, and why is logged: the run still continues.
func (b *backend) withTakenProject(ctx context.Context, id int64, o cli.RunOptions) cli.RunOptions {
	got, err := b.withRepoProject(ctx, o)
	if err != nil {
		b.cfg.Log.Error("find the project kept for the run's repo; it continues without one", "run", id, "err", err)
		return o
	}
	if got.ProjectName == o.ProjectName {
		return o
	}
	if err := b.event(ctx, id, EventProjectTaken, "run", got.ProjectName); err != nil {
		b.cfg.Log.Error("record the project the run takes", "run", id, "err", err)
	}
	b.cfg.Log.Info("a continued run takes the project kept for its repo", "run", id, "project", got.ProjectName, "repo", o.GitHubRepo)
	return got
}
