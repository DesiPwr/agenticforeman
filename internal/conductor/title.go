package conductor

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// ChangeReader reads the change a pushed commit makes on a base branch:
// its commits' subjects and its files. *github.Client is one.
type ChangeReader interface {
	BranchChange(ctx context.Context, base, head string) (commits, files []string, err error)
}

// Retitler reads and sets an open pull request's title. *github.Client is
// one.
type Retitler interface {
	PRReader
	EditTitle(ctx context.Context, number int, title string) error
}

var (
	_ ChangeReader = (*github.Client)(nil)
	_ Retitler     = (*github.Client)(nil)
)

// title is t's pull request title, read from the change head makes on the
// run's base as the conductor reads its own branch's: a worker's
// pull request is titled as the conductor's build of the same change is.
func (w *RunWorkers) title(ctx context.Context, prs any, t tracker.Ticket, head string) (string, error) {
	if w.run.Title == nil {
		return t.Key + ": " + t.Title, nil
	}
	r, ok := prs.(ChangeReader)
	if !ok {
		return "", errors.New("title the pull request: this server's GitHub cannot read the branch's change")
	}
	commits, files, err := r.BranchChange(ctx, w.run.Base, head)
	if err != nil {
		return "", fmt.Errorf("title the pull request: %w", err)
	}
	title, err := w.run.Title(t, naming.Change{Commits: commits, Files: files})
	if err != nil {
		return "", fmt.Errorf("title the pull request: %w", err)
	}
	return title, nil
}

// retitleKept titles pull request pr, kept from t's earlier work, from its
// change when its title does not fit, such as one a worker gave
// it before titles were read from the change. A title that cannot be set
// is logged: the pull request holds the work either way.
func (w *RunWorkers) retitleKept(ctx context.Context, t tracker.Ticket, pr int, head string) {
	if w.run.Title == nil || w.run.TitleFits == nil || w.d.cfg.GitHub == nil {
		return
	}
	if err := w.retitle(ctx, t, pr, head); err != nil {
		w.d.cfg.Log.Warn("retitle a kept pull request", "ticket", t.Key, "pr", pr, "err", err)
	}
}

func (w *RunWorkers) retitle(ctx context.Context, t tracker.Ticket, pr int, head string) error {
	prs, err := w.d.cfg.GitHub(w.run.Repo)
	if err != nil {
		return err
	}
	r, ok := prs.(Retitler)
	if !ok {
		return errors.New("this server's GitHub cannot retitle pull requests")
	}
	p, err := r.Pull(ctx, pr)
	if err != nil {
		return err //nolint:wrapcheck // GitHub errors name the pull request
	}
	if w.run.TitleFits(t, p.Title) {
		return nil
	}
	want, err := w.title(ctx, prs, t, head)
	if err != nil || want == p.Title {
		return err
	}
	return r.EditTitle(ctx, pr, want) //nolint:wrapcheck // it names the pull request
}
