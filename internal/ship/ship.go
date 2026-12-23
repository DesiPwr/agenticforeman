// Package ship takes a built ticket to a pull request and, once a person
// merges it, to Done. afm never merges: Poll only notices merges.
package ship

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Tracker is the part of the ticket tracker shipping needs.
type Tracker interface {
	// Get reads a ticket's status, so a merged one the tracker already
	// has done is not moved again.
	Get(ctx context.Context, key string) (tracker.Ticket, error)
	MoveTo(ctx context.Context, key, state string) error
	Comment(ctx context.Context, key, body string) error
}

// Host is the part of the code host shipping needs.
type Host interface {
	FindOpen(ctx context.Context, head string) (github.PR, bool, error)
	Create(ctx context.Context, p github.NewPR) (github.PR, error)
	State(ctx context.Context, number int) (github.Status, error)
	// MarkDraft converts a pull request back to a draft; its error wraps
	// github.ErrNoDrafts where the repo has none.
	MarkDraft(ctx context.Context, number int) error
}

// PushFunc publishes a branch. In production it is github.Push, which never
// forces.
type PushFunc func(ctx context.Context, dir, remote, branch string) error

// CheckFunc decides whether a ticket's branch may be published. In
// production it is the surface push check, which refuses a branch touching
// a surface the ticket holds no lease on.
type CheckFunc func(ctx context.Context, key, dir, branch string) error

// Config names the base branch, the remote, and the tracker states a ticket
// moves to when its PR opens and when it merges. Check, when set, runs
// before every push. Title titles a ticket's pull request from its key,
// title and the change its branch made, in the pack's shape; nil keeps
// afm's own. Change reads that change from a worktree; nil reads none, so
// the title takes its type and scope from the ticket alone. Warn, when set, tells
// the operator of what did not stop shipping but changes what people see,
// such as a repo without draft pull requests. GitHubRepo, when set, is the
// owner/name every worktree's remote must name before anything is pushed.
type Config struct {
	Base        string
	Remote      string
	GitHubRepo  string
	ReviewState string
	DoneState   string
	Check       CheckFunc
	Title       func(key, title string, ch naming.Change) (string, error)
	Change      func(ctx context.Context, dir string) (naming.Change, error)
	// Unchanged, when set, finds a branch with no file changed, which gets
	// no pull request.
	Unchanged UnchangedFunc
	Warn      func(ctx context.Context, key, text string)
}

// Retitler is the part of the code host correcting a pull request's title
// needs. *github.Client is one.
type Retitler interface {
	Pull(ctx context.Context, number int) (github.Pull, error)
	PullCommits(ctx context.Context, number int) ([]string, error)
	EditTitle(ctx context.Context, number int, title string) error
}

// Publisher ships tickets.
type Publisher struct {
	tracker Tracker
	host    Host
	push    PushFunc
	cfg     Config
	// noDrafts warns of a repo without drafts once, not on every push.
	noDrafts sync.Once
}

// Ticket is what shipping needs to know about a ticket.
type Ticket struct {
	Key         string
	Title       string
	URL         string
	Description string
}

// Work is a built ticket: its worktree, branch, and the agent's summary.
type Work struct {
	Dir     string
	Branch  string
	Summary string
	// Follows is the merged pull request a tester sent the ticket back
	// from, which the new one links to; 0 for a first build.
	Follows int
	// Sections are the builder's own sections of the description, set
	// after afm's on every push.
	Sections []Section
	// PR is the ticket's pull request so far, 0 for none: one that has
	// merged ends the ticket, so Publish opens no other.
	PR int
}

// ErrMerged is Publish refusing to push or open a pull request for a
// ticket whose pull request has merged: a round still running when a
// person merged it has nothing left to ship.
var ErrMerged = errors.New("its pull request has merged, so afm pushes nothing and opens no other")

// Waiting is a ticket whose pull request is open.
type Waiting struct {
	Key string
	PR  int
}

// Merged is a ticket whose pull request a person merged.
type Merged struct {
	Key    string
	PR     int
	Commit string
}

// Polled is what one poll found. Closed pull requests were closed without
// merging; their tickets are left where they are for a person to decide.
type Polled struct {
	Merged  []Merged
	Closed  []Waiting
	Unmoved []Unmoved
}

// Unmoved is a merged ticket whose tracker move failed. NoChange is one
// finished without a pull request, as its branch changed no file.
type Unmoved struct {
	Merged
	URL      string
	Err      error
	NoChange bool
}

// New checks cfg and returns a publisher.
func New(tracker Tracker, host Host, push PushFunc, cfg Config) (*Publisher, error) {
	if cfg.Base == "" || cfg.Remote == "" || cfg.ReviewState == "" || cfg.DoneState == "" {
		return nil, errors.New("ship: base, remote, review state and done state are all required")
	}
	if cfg.Title == nil {
		cfg.Title = naming.Shapes{}.PRTitleFor
	}
	return &Publisher{tracker: tracker, host: host, push: push, cfg: cfg}, nil
}

// Checks reports whether a check runs before every push.
func (p *Publisher) Checks() bool { return p.cfg.Check != nil }

// SkipsUnchanged reports whether a branch with no file changed is refused a
// pull request.
func (p *Publisher) SkipsUnchanged() bool { return p.cfg.Unchanged != nil }

// Publish pushes the ticket's branch, opens its pull request as a draft (or
// finds the one already open), and moves the ticket to the review state.
// An open pull request ready for review is made a draft before the push,
// so no one is asked to review what CI has not passed; afm marks it ready
// again once it is green. Publishing again is safe: it reuses the open
// pull request and does not comment twice.
func (p *Publisher) Publish(ctx context.Context, t Ticket, w Work) (github.PR, error) {
	criteria := tracker.Criteria(t.Description)
	if criteria == "" {
		return github.PR{}, fmt.Errorf("ship %s: no acceptance criteria, so no pull request", t.Key)
	}
	if err := p.checkPush(ctx, t.Key, w); err != nil {
		return github.PR{}, fmt.Errorf("ship %s: %w", t.Key, err)
	}
	pr, found, err := p.openFor(ctx, t.Key, w)
	if err != nil {
		return pr, err
	}
	// A title out of its shape is refused before anything is pushed.
	title, err := p.newTitle(ctx, t, w, found)
	if err != nil {
		return github.PR{}, fmt.Errorf("ship %s: %w", t.Key, err)
	}
	if err := p.push(ctx, w.Dir, p.cfg.Remote, w.Branch); err != nil {
		return github.PR{}, fmt.Errorf("ship %s: %w", t.Key, err)
	}
	if !found {
		if pr, err = p.create(ctx, t, w, title, criteria); err != nil {
			return github.PR{}, fmt.Errorf("ship %s: %w", t.Key, err)
		}
	} else {
		p.writeSections(ctx, t.Key, pr.Number, w.Summary, w.Sections)
	}
	// A ticket the tracker has done stays there: afm never moves one out
	// of a done state.
	if !p.pastMerge(ctx, t.Key) {
		if err := p.tracker.MoveTo(ctx, t.Key, p.cfg.ReviewState); err != nil {
			return pr, fmt.Errorf("ship %s: %w", t.Key, err)
		}
	}
	if !found {
		if err := p.tracker.Comment(ctx, t.Key, "Pull request opened: "+pr.URL); err != nil {
			return pr, fmt.Errorf("ship %s: %w", t.Key, err)
		}
	}
	return pr, nil
}

// Merged reports whether pull request pr has merged, with its status as
// GitHub has it now.
func (p *Publisher) Merged(ctx context.Context, pr int) (github.Status, bool, error) {
	st, err := p.host.State(ctx, pr)
	if err != nil {
		return github.Status{}, false, fmt.Errorf("read pull request #%d: %w", pr, err)
	}
	return st, st.State == github.Merged, nil
}

// openFor finds the open pull request of w's branch, made a draft before
// the push, or found false for none. A ticket whose own pull request has
// merged gets none: refuseMerged's answer. One with no pull request yet and
// no file changed gets a *NoChange.
func (p *Publisher) openFor(ctx context.Context, key string, w Work) (github.PR, bool, error) {
	pr, found, err := p.host.FindOpen(ctx, w.Branch)
	switch {
	case err != nil:
		return github.PR{}, false, fmt.Errorf("ship %s: %w", key, err)
	case found && !pr.Draft:
		return p.toDraft(ctx, key, pr), true, nil
	case found:
		return pr, true, nil
	case w.PR != 0:
		merged, err := p.refuseMerged(ctx, key, w.PR)
		return merged, false, err
	}
	if err := p.unchanged(ctx, w); err != nil {
		return github.PR{}, false, fmt.Errorf("ship %s: %w", key, err)
	}
	return github.PR{}, false, nil
}

// refuseMerged refuses to ship key once its pull request pr has merged,
// returning pr and an error wrapping ErrMerged; a read that fails refuses
// too, as a second pull request is worse than a retry.
func (p *Publisher) refuseMerged(ctx context.Context, key string, pr int) (github.PR, error) {
	st, merged, err := p.Merged(ctx, pr)
	if err != nil {
		return github.PR{}, fmt.Errorf("ship %s: %w", key, err)
	}
	if merged {
		return github.PR{Number: pr, URL: st.URL}, fmt.Errorf("ship %s: pull request #%d: %w", key, pr, ErrMerged)
	}
	return github.PR{}, nil
}

// checkPush refuses w's branch before anything about it changes: a
// worktree whose remote is not the run's repo first, as it would push that
// repo's code as a branch of this one, then the configured check.
func (p *Publisher) checkPush(ctx context.Context, key string, w Work) error {
	if p.cfg.GitHubRepo != "" {
		if err := github.CheckRemote(ctx, w.Dir, p.cfg.Remote, p.cfg.GitHubRepo); err != nil {
			return err //nolint:wrapcheck // the caller says which ticket
		}
	}
	if p.cfg.Check != nil {
		return p.cfg.Check(ctx, key, w.Dir, w.Branch)
	}
	return nil
}

// create opens the ticket's pull request as a draft, or ready for review
// where the repo has no drafts.
func (p *Publisher) create(ctx context.Context, t Ticket, w Work, title, criteria string) (github.PR, error) {
	np := github.NewPR{Base: p.cfg.Base, Head: w.Branch, Title: title, Body: body(t, w, criteria), Draft: true}
	pr, err := p.host.Create(ctx, np)
	if !errors.Is(err, github.ErrNoDrafts) {
		return pr, err //nolint:wrapcheck // the caller says which ticket
	}
	p.warnNoDrafts(ctx, t.Key)
	np.Draft = false
	return p.host.Create(ctx, np) //nolint:wrapcheck // as above
}

// newTitle is the title of the pull request Publish opens; empty when one is
// open already, as it keeps its title.
func (p *Publisher) newTitle(ctx context.Context, t Ticket, w Work, open bool) (string, error) {
	if open {
		return "", nil
	}
	return p.title(ctx, t, w)
}

// title is the ticket's pull request title, its type and scope read from
// the change its worktree's branch made. A title the shape refuses even
// once built again is an error: GitHub's checks would refuse it too.
func (p *Publisher) title(ctx context.Context, t Ticket, w Work) (string, error) {
	var ch naming.Change
	if p.cfg.Change != nil {
		var err error
		if ch, err = p.cfg.Change(ctx, w.Dir); err != nil {
			return "", fmt.Errorf("title the pull request: %w", err)
		}
	}
	title, err := p.cfg.Title(t.Key, t.Title, ch)
	if err != nil {
		return "", fmt.Errorf("title the pull request: %w", err)
	}
	return title, nil
}

// PRTitle is the open pull request pr's title as GitHub has it now.
func (p *Publisher) PRTitle(ctx context.Context, pr int) (string, error) {
	h, ok := p.host.(Retitler)
	if !ok {
		return "", errors.New("ship: this code host cannot read pull request titles")
	}
	pull, err := h.Pull(ctx, pr)
	if err != nil {
		return "", fmt.Errorf("read the title of pull request %d: %w", pr, err)
	}
	return pull.Title, nil
}

// Retitle sets the ticket's open pull request pr's title to its shape, the
// type and scope read from the pull request's commits and its changed
// files, and returns the title it set: empty when the title was that
// already, so a check refusing it is not the title's fault.
func (p *Publisher) Retitle(ctx context.Context, key, title string, pr int, files []string) (string, error) {
	h, ok := p.host.(Retitler)
	if !ok {
		return "", errors.New("ship: this code host cannot edit pull request titles")
	}
	pull, err := h.Pull(ctx, pr)
	if err != nil {
		return "", fmt.Errorf("retitle pull request %d: %w", pr, err)
	}
	commits, err := h.PullCommits(ctx, pr)
	if err != nil {
		return "", fmt.Errorf("retitle pull request %d: %w", pr, err)
	}
	want, err := p.cfg.Title(key, title, naming.Change{Commits: commits, Files: files})
	if err != nil {
		return "", fmt.Errorf("retitle pull request %d: %w", pr, err)
	}
	if want == pull.Title {
		return "", nil
	}
	if err := h.EditTitle(ctx, pr, want); err != nil {
		return "", err //nolint:wrapcheck // it names the pull request
	}
	return want, nil
}

// toDraft makes an open pull request a draft before a push. A repo without
// drafts, or GitHub failing to convert it, is warned of and the push goes
// on: a CI fix held back for it would help no one.
func (p *Publisher) toDraft(ctx context.Context, key string, pr github.PR) github.PR {
	err := p.host.MarkDraft(ctx, pr.Number)
	switch {
	case err == nil:
		pr.Draft = true
	case errors.Is(err, github.ErrNoDrafts):
		p.warnNoDrafts(ctx, key)
	default:
		p.warn(ctx, key, fmt.Sprintf("pushed to pull request #%d without making it a draft first, so it stays ready for review while its CI runs: %v",
			pr.Number, err))
	}
	return pr
}

// NoDraftsWarning is what the operator is told of a repo without draft
// pull requests.
const NoDraftsWarning = "this repo has no draft pull requests (its GitHub plan), so afm opens them ready for review: " +
	"GitHub asks its code owners to review each one as it opens, before its CI has run"

func (p *Publisher) warnNoDrafts(ctx context.Context, key string) {
	p.noDrafts.Do(func() { p.warn(ctx, key, NoDraftsWarning) })
}

func (p *Publisher) warn(ctx context.Context, key, text string) {
	if p.cfg.Warn != nil {
		p.cfg.Warn(ctx, key, text)
	}
}

// Body is the description Publish opens a pull request with for t and w,
// so the review gate can judge the text afm will publish.
func Body(t Ticket, w Work) string {
	return body(t, w, tracker.Criteria(t.Description))
}

func body(t Ticket, w Work, criteria string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Ticket: [%s](%s)\n\n", t.Key, t.URL)
	if w.Follows != 0 {
		fmt.Fprintf(&b, "Follows #%d, which QA sent back.\n\n", w.Follows)
	}
	if summary := strings.TrimSpace(w.Summary); summary != "" {
		fmt.Fprintf(&b, "## Summary\n\n%s\n\n", summary)
	}
	fmt.Fprintf(&b, "## Acceptance criteria\n\n%s\n", criteria)
	return WithSections(b.String(), w.Sections)
}

// Poll checks each waiting pull request once. A merged one moves its ticket
// to the done state with a comment naming the pull request. A merged pull
// request is reported merged whatever the tracker does: a move
// that failed is in Unmoved as well, for the caller to try again with
// FinishMerge, and is not among the errors. One failure does not stop the
// rest; all failures to read a pull request are returned together.
func (p *Publisher) Poll(ctx context.Context, waiting []Waiting) (Polled, error) {
	var res Polled
	var errs []error
	for _, w := range waiting {
		st, err := p.host.State(ctx, w.PR)
		if err != nil {
			errs = append(errs, fmt.Errorf("poll %s: %w", w.Key, err))
			continue
		}
		switch st.State {
		case github.Closed:
			res.Closed = append(res.Closed, w)
		case github.Merged:
			m := Merged{Key: w.Key, PR: w.PR, Commit: st.MergeCommit}
			res.Merged = append(res.Merged, m)
			u := Unmoved{Merged: m, URL: st.URL}
			if err := p.FinishMerge(ctx, u); err != nil {
				u.Err = err
				res.Unmoved = append(res.Unmoved, u)
			}
		}
	}
	return res, errors.Join(errs...)
}

// FinishMerge moves a merged ticket to the done state with a comment naming
// its merge. A ticket the tracker already has at or past the done state, as
// a tracker that closes a ticket on its merge does, is left as it is with
// nothing written; so is one whose move reads back past it.
func (p *Publisher) FinishMerge(ctx context.Context, u Unmoved) error {
	if p.pastMerge(ctx, u.Key) {
		return nil
	}
	if err := p.tracker.MoveTo(ctx, u.Key, p.cfg.DoneState); err != nil {
		if errors.Is(err, tracker.ErrReadBack) && p.pastMerge(ctx, u.Key) {
			return nil
		}
		return fmt.Errorf("move merged %s: %w", u.Key, err)
	}
	// RecordNoChange already said why the ticket is done.
	if u.NoChange {
		return nil
	}
	if err := p.tracker.Comment(ctx, u.Key, "Merged: "+u.URL); err != nil {
		return fmt.Errorf("comment on merged %s: %w", u.Key, err)
	}
	return nil
}

// pastMerge reports whether the tracker has key at or past the done state.
// A ticket it cannot read is not: the move is tried, as before.
func (p *Publisher) pastMerge(ctx context.Context, key string) bool {
	t, err := p.tracker.Get(ctx, key)
	return err == nil && tracker.Closed(t.Status, p.cfg.DoneState)
}
