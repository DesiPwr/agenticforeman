package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Events the sweep records for what afm noticed outside a run. A merge's
// body is a mergeNoticed, under the ticket; a plan's is why it is
// superseded, under planSubject.
const (
	EventMergeNoticed   = "merge_noticed"
	EventPlanSuperseded = "plan_superseded"
)

// sweepInterval is how often afm serve looks for what changed outside its
// runs. Each held or stalled ticket costs a GitHub call or two a sweep.
const sweepInterval = 5 * time.Minute

// mergeNoticed is a held or stalled ticket's pull request that merged
// outside afm: who merged it and what the ticket was until then.
type mergeNoticed struct {
	PR     int    `json:"pr"`
	URL    string `json:"url,omitempty"`
	Commit string `json:"commit,omitempty"`
	By     string `json:"by,omitempty"`
	Was    string `json:"was"`
}

// mergeFinder lists a repository's merged pull requests. *github.Client is
// one.
type mergeFinder interface {
	FindMerged(ctx context.Context, head, text string) ([]github.MergedPull, error)
}

// ticketMover moves a ticket to a status and comments on it. Every tracker
// is one.
type ticketMover interface {
	ticketGetter
	MoveTo(ctx context.Context, key, target string) error
	Comment(ctx context.Context, key, body string) error
}

// startSweep sweeps now and then every interval until the returned stop is
// called, which returns once the sweep in progress has ended.
func (b *backend) startSweep(ctx context.Context, interval time.Duration) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			b.sweep(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// sweep notices what changed outside afm's runs: held and stalled tickets
// whose pull request merged, plans no person will approve now, bases an
// afm merge turned red (see repairBases), and pull requests waiting on a
// person (see watchPRs). A
// failure is logged and the next sweep tries again.
func (b *backend) sweep(ctx context.Context) {
	if err := b.noticeMerges(ctx); err != nil {
		b.cfg.Log.Warn("look for held tickets merged outside afm", "err", err)
	}
	// Merges are recorded first, so a held ticket waiting on one resumes in
	// the same sweep.
	if err := b.noticePRMerges(ctx); err != nil {
		b.cfg.Log.Warn("look for pull requests merged with no merge recorded", "err", err)
	}
	if err := b.resumeMergeWaits(ctx); err != nil {
		b.cfg.Log.Warn("resume held tickets whose awaited ticket merged", "err", err)
	}
	if err := b.supersedePlans(ctx); err != nil {
		b.cfg.Log.Warn("look for superseded plans", "err", err)
	}
	if err := b.noticeBounces(ctx); err != nil {
		b.cfg.Log.Warn("look for tickets QA sent back", "err", err)
	}
	if err := b.noticeQAPassed(ctx); err != nil {
		b.cfg.Log.Warn("read the status of tickets QA sent back", "err", err)
	}
	if err := b.fileIntakeQuestions(ctx); err != nil {
		b.cfg.Log.Warn("file intake questions in the tracker", "err", err)
	}
	if err := b.readAnswers(ctx); err != nil {
		b.cfg.Log.Warn("read answers to decisions in the tracker", "err", err)
	}
	if err := b.applyRepoAnswers(ctx); err != nil {
		b.cfg.Log.Warn("apply repo answers to waiting plans", "err", err)
	}
	b.repairBases(ctx)
	b.retrySetupStalls(ctx)
	if err := b.watchPRs(ctx); err != nil {
		b.cfg.Log.Warn("watch pull requests waiting on a person", "err", err)
	}
}

// sweptStates are the states of tickets noticeMerges looks for a merge of.
var sweptStates = []string{scheduler.StateHeld, scheduler.StateStalled, scheduler.StateInterrupted}

// merges is one sweep's GitHub clients and tracker, each opened when first
// needed.
type merges struct {
	b       *backend
	finders map[string]mergeFinder
	mover   ticketMover
}

// noticeMerges marks done every held, stalled or interrupted ticket, in
// any run, whose pull request merged, whoever merged it. An interrupted
// one is of a run that stopped before it saw its merge, which the merge
// line otherwise counts as not merged.
func (b *backend) noticeMerges(ctx context.Context) error {
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	m := &merges{b: b, finders: map[string]mergeFinder{}}
	var errs []error
	for _, r := range runs {
		tickets, err := b.st.ListTickets(ctx, r.ID)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		for _, t := range tickets {
			if ticketRepo(r, t) == "" || !slices.Contains(sweptStates, t.State) {
				continue
			}
			if err := m.check(ctx, r, t); err != nil {
				errs = append(errs, fmt.Errorf("%s in run %d: %w", t.Key, r.ID, err))
			}
		}
	}
	return errors.Join(errs...)
}

// ticketRepo is the GitHub repo a run's ticket was built in: its own, or the
// run's for a ticket recorded before tickets carried one.
func ticketRepo(r store.Run, t store.Ticket) string { return cmp.Or(t.Repo, r.Repo) }

// check marks the ticket done if its pull request merged.
func (m *merges) check(ctx context.Context, r store.Run, t store.Ticket) error {
	// Only a merge after the run recorded the ticket finishes it: a ticket
	// merged in an earlier run and reopened has that old pull request too.
	since := t.StartedAt
	if since.Before(r.StartedAt) {
		since = r.StartedAt
	}
	pr, ok, err := m.merged(ctx, ticketRepo(r, t), t, since)
	if err != nil || !ok {
		return err
	}
	record, err := m.settleMove(ctx, r, t, func(ctx context.Context) error { return m.moveDone(ctx, t, pr) })
	if err != nil || !record {
		return err
	}
	if err := m.b.st.MarkTicketMerged(ctx, r.ID, t.Key, scheduler.StateDone, cmp.Or(pr.Head, t.Branch), pr.Number); err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	body, err := json.Marshal(mergeNoticed{PR: pr.Number, URL: pr.URL, Commit: pr.MergeCommit, By: pr.MergedBy, Was: t.State})
	if err != nil {
		return fmt.Errorf("record the merge: %w", err)
	}
	m.b.cfg.Log.Info("merged outside afm", "run", r.ID, "ticket", t.Key, "pr", pr.Number, "by", pr.MergedBy, "was", t.State)
	return m.b.event(ctx, r.ID, EventMergeNoticed, t.Key, string(body))
}

// merged finds the ticket's pull request merged after since: the newest
// from its branch, or else one whose number, title or branch names the
// ticket. One whose merge time is unknown is not taken.
func (m *merges) merged(ctx context.Context, repo string, t store.Ticket, since time.Time) (github.MergedPull, bool, error) {
	f, err := m.finder(repo)
	if err != nil {
		return github.MergedPull{}, false, err
	}
	if t.Branch != "" {
		prs, err := f.FindMerged(ctx, t.Branch, "")
		if err != nil {
			return github.MergedPull{}, false, err //nolint:wrapcheck // github errors name the branch
		}
		if pr, ok := firstAfter(prs, since, func(github.MergedPull) bool { return true }); ok {
			return pr, true, nil
		}
	}
	prs, err := f.FindMerged(ctx, "", t.Key)
	if err != nil {
		return github.MergedPull{}, false, err //nolint:wrapcheck // github errors name the search
	}
	pr, ok := firstAfter(prs, since, func(pr github.MergedPull) bool {
		return (t.PR != 0 && pr.Number == t.PR) || names(pr.Title, t.Key) || names(pr.Head, t.Key)
	})
	return pr, ok, nil
}

// firstAfter is the first of prs merged after since that ok accepts.
func firstAfter(prs []github.MergedPull, since time.Time, ok func(github.MergedPull) bool) (github.MergedPull, bool) {
	for _, pr := range prs {
		if pr.MergedAt.After(since) && ok(pr) {
			return pr, true
		}
	}
	return github.MergedPull{}, false
}

// names reports whether s names the ticket key as a word of its own, in
// any case: "fix" and "afm/dev-1-fix" name DEV-1, "DEV-12" does not.
func names(s, key string) bool {
	s, key = strings.ToUpper(s), strings.ToUpper(key)
	for i := 0; ; {
		j := strings.Index(s[i:], key)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(key)
		if (start == 0 || !wordChar(s[start-1])) && (end == len(s) || !wordChar(s[end])) {
			return true
		}
		i = start + 1
	}
}

// wordChar reports whether c, of an upper-cased string, is a letter or digit.
func wordChar(c byte) bool { return ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') }

func (m *merges) finder(repo string) (mergeFinder, error) {
	if f, ok := m.finders[repo]; ok {
		return f, nil
	}
	open := m.b.cfg.Merges
	if open == nil {
		open = func(repo string) (mergeFinder, error) { return m.b.cfg.GitHub.Client(repo) }
	}
	f, err := open(repo)
	if err != nil {
		return nil, fmt.Errorf("open GitHub for %s: %w", repo, err)
	}
	m.finders[repo] = f
	return f, nil
}

// moveDone moves the ticket to the tracker's done status with a comment
// naming the merge, as for a merge afm saw, unless its status is past
// afm's own: a tester has moved it on, and the tracker is left as it is.
// A move that fails but leaves it past them, as a tracker's
// read-back of a ticket a tester moved on does, counts as done.
func (m *merges) moveDone(ctx context.Context, t store.Ticket, pr github.MergedPull) error {
	if m.mover == nil {
		open := m.b.cfg.Mover
		if open == nil {
			p := m.b.cfg.Pack
			open = func() (ticketMover, error) { return openServerTracker(p, os.Getenv, m.b.cfg.Linear, m.b.st) }
		}
		tr, err := open()
		if err != nil {
			return fmt.Errorf("open the tracker: %w", err)
		}
		m.mover = tr
	}
	statuses := m.b.cfg.Pack.Statuses
	done := statuses.Done
	got, err := m.mover.Get(ctx, t.Key)
	if err != nil {
		return fmt.Errorf("read it from the tracker: %w", err)
	}
	if pastAfm(statuses, got.Status) {
		return nil
	}
	if err := m.mover.MoveTo(ctx, t.Key, done); err != nil {
		if now, getErr := m.mover.Get(ctx, t.Key); getErr == nil && pastAfm(statuses, now.Status) {
			m.b.cfg.Log.Info("the move failed but the ticket is past afm's statuses: the tracker is left as it is",
				"ticket", t.Key, "status", now.Status, "err", err)
			return nil
		}
		return fmt.Errorf("move it to %s: %w", done, err)
	}
	msg := fmt.Sprintf("Merged: %s as %s, outside afm while the ticket was %s.", pr.URL, pr.MergeCommit, t.State)
	if err := m.mover.Comment(ctx, t.Key, msg); err != nil {
		return fmt.Errorf("comment on the merge: %w", err)
	}
	return nil
}

// supersedePlans records, once, each waiting plan that is now superseded,
// so its timeline says when afm noticed and why.
func (b *backend) supersedePlans(ctx context.Context) error {
	runs, err := b.st.ListRuns(ctx, store.RunPlanned)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	for _, r := range runs {
		if err := b.supersede(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

// supersede records that the planned run's plan is superseded, if it is and
// that is not recorded yet.
func (b *backend) supersede(ctx context.Context, r store.Run) error {
	saved, err := b.st.GetPlan(ctx, r.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	st, err := b.planState(ctx, r, saved)
	if err != nil || st.state != api.PlanSuperseded {
		return err
	}
	seen, err := b.st.ListSubjectEvents(ctx, r.ID, planSubject, EventPlanSuperseded)
	if err != nil || len(seen) > 0 {
		return err //nolint:wrapcheck // as above
	}
	b.cfg.Log.Info("plan superseded", "run", r.ID, "epic", r.Epic, "why", st.superseded)
	return b.event(ctx, r.ID, EventPlanSuperseded, planSubject, st.superseded)
}
