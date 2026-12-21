package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// openPR is a ticket's open afm pull request in the run that opened it,
// with the run's approved plan (nil when it has none).
type openPR struct {
	run    store.Run
	ticket store.Ticket
	plan   *plan.Plan
}

func (o openPR) repo() string { return ticketRepo(o.run, o.ticket) }

// EpicMerges is the epic's Ready to merge: every open afm pull request of
// its tickets across its runs and repos, in build order, each with whether
// it is ready to merge and why not.
func (b *backend) EpicMerges(ctx context.Context, epic string) (api.EpicMerges, error) {
	open, err := b.epicPRs(ctx, epic)
	if err != nil {
		return api.EpicMerges{}, err
	}
	out := api.EpicMerges{Epic: epic}
	var lines []string
	for _, o := range open {
		pr, f := b.mergeAssess(ctx, o)
		if pr.Ready {
			out.Ready++
		}
		out.PRs = append(out.PRs, pr)
		if pr.Line != "" && !slices.Contains(lines, o.repo()) {
			lines = append(lines, o.repo())
		}
		if red := f.Base.Red(); red != "" && !slices.Contains(out.Stopped, o.repo()+": "+red) {
			out.Stopped = append(out.Stopped, o.repo()+": "+red)
		}
	}
	slices.SortStableFunc(out.PRs, func(a, c api.MergePR) int { return fixesFirst(a.FixesRed, c.FixesRed) })
	for i := range out.PRs {
		out.PRs[i].Order = i + 1
	}
	out.SteppedOut = b.lineSteps(ctx, lines, out.PRs)
	// afm keeps watching a base it merged the epic's work into after its
	// last pull request into it has gone.
	runs, err := b.st.EpicRuns(ctx, epic)
	if err != nil {
		return api.EpicMerges{}, err //nolint:wrapcheck // the store says what it was doing
	}
	bases := b.watchedBases(ctx, runs)
	addBaseNotices(&out, b.redBases(ctx, bases))
	out.Repairs = b.repairLines(ctx, bases)
	return out, nil
}

// addBaseNotices adds each base notice to out as "<repo>: <why>", once: a
// red base to Stopped, a cancelled one to Cancelled.
func addBaseNotices(out *api.EpicMerges, items []api.InboxItem) {
	for _, it := range items {
		s := it.Subject + ": " + it.Text
		switch {
		case it.Kind == api.InboxBaseCancelled && !slices.Contains(out.Cancelled, s):
			out.Cancelled = append(out.Cancelled, s)
		case it.Kind == api.InboxBaseRed && !slices.Contains(out.Stopped, s):
			out.Stopped = append(out.Stopped, s)
		}
	}
}

// lineSteps are the tickets that stepped out of repos' merge lines, but
// those already shown in shown with their turn.
func (b *backend) lineSteps(ctx context.Context, repos []string, shown []api.MergePR) []api.LineStep {
	var out []api.LineStep
	for _, repo := range repos {
		for _, s := range b.steppedOut(ctx, repo) {
			if slices.ContainsFunc(shown, func(p api.MergePR) bool { return p.Ticket == s.ticket.Key }) {
				continue
			}
			out = append(out, api.LineStep{Ticket: s.ticket.Key, Repo: s.repo(), PR: s.ticket.PR, Why: s.why})
		}
	}
	return out
}

// MergeCheck is whether a ticket's pull request is ready to merge, in run
// ref, or the newest run with one (of repo, when given).
func (b *backend) MergeCheck(ctx context.Context, ref api.RunRef, key, repo string) (api.MergePR, error) {
	r, t, _, err := b.withPR(ctx, ref, key, repo)
	if err != nil {
		return api.MergePR{}, err
	}
	p, err := b.approvedPlan(ctx, r.ID)
	if err != nil {
		return api.MergePR{}, err
	}
	return b.mergeView(ctx, openPR{run: r, ticket: t, plan: p}), nil
}

// MergeEpicPR merges one of the epic's pull requests a person confirmed,
// once it is ready: one that is not wraps ErrConflict, naming what it
// waits on.
func (b *backend) MergeEpicPR(ctx context.Context, epic, key string, o api.EpicMergeRequest) (api.MergeResult, error) {
	if !o.Confirm {
		return api.MergeResult{}, fmt.Errorf("%w: afm merges only what a person confirmed", api.ErrInvalid)
	}
	open, err := b.epicPRs(ctx, epic)
	if err != nil {
		return api.MergeResult{}, err
	}
	i := slices.IndexFunc(open, func(p openPR) bool { return p.ticket.Key == key })
	if i < 0 {
		return api.MergeResult{}, fmt.Errorf("epic %s has no open pull request for %s: %w", epic, key, api.ErrNotFound)
	}
	return b.mergeReady(ctx, open[i], o.By)
}

// MergeEpicReady merges the epic's pull requests a person confirmed, one at
// a time in build order, each checked again just before. It stops at the
// first that is no longer ready or does not merge, and says why; the rest
// are left.
func (b *backend) MergeEpicReady(ctx context.Context, epic string, o api.EpicMergeAllRequest) (api.EpicMergeAll, error) {
	if !o.Confirm || len(o.Tickets) == 0 {
		return api.EpicMergeAll{}, fmt.Errorf("%w: afm merges only the pull requests a person confirmed", api.ErrInvalid)
	}
	open, err := b.epicPRs(ctx, epic)
	if err != nil {
		return api.EpicMergeAll{}, err
	}
	for _, k := range o.Tickets {
		if !slices.ContainsFunc(open, func(p openPR) bool { return p.ticket.Key == k }) {
			return api.EpicMergeAll{}, fmt.Errorf("epic %s has no open pull request for %s: %w", epic, k, api.ErrNotFound)
		}
	}
	todo := b.fixesRedFirst(ctx, slices.DeleteFunc(open, func(p openPR) bool { return !slices.Contains(o.Tickets, p.ticket.Key) }))
	out := api.EpicMergeAll{Epic: epic}
	for i, p := range todo {
		res, err := b.mergeReady(ctx, p, o.By)
		if err != nil {
			out.Failed, out.Reason = p.ticket.Key, err.Error()
			for _, l := range todo[i+1:] {
				out.Left = append(out.Left, l.ticket.Key)
			}
			b.cfg.Log.Info("merge all stopped", "epic", epic, "ticket", p.ticket.Key, "err", err)
			return out, nil
		}
		out.Merged = append(out.Merged, res)
	}
	return out, nil
}

// fixesRedFirst is open in merge order: those that fix a red base first,
// since every other pull request into it waits for that, then build order.
func (b *backend) fixesRedFirst(ctx context.Context, open []openPR) []openPR {
	fixes := map[string]bool{}
	for _, o := range open {
		fixes[o.ticket.Key] = b.mergeView(ctx, o).FixesRed
	}
	slices.SortStableFunc(open, func(a, c openPR) int { return fixesFirst(fixes[a.ticket.Key], fixes[c.ticket.Key]) })
	return open
}

// fixesFirst orders a pull request that fixes red main before one that
// does not, and keeps the order of two alike.
func fixesFirst(a, c bool) int {
	switch {
	case a == c:
		return 0
	case a:
		return -1
	}
	return 1
}

// mergeReady checks a pull request is ready now, then merges it as by. One
// whose CI ran on an older base, with no update asked for yet, is brought
// up to date instead, so its CI runs on the new base.
func (b *backend) mergeReady(ctx context.Context, o openPR, by string) (api.MergeResult, error) {
	prs, err := b.cfg.PRs(o.repo())
	if err != nil {
		return api.MergeResult{}, err
	}
	return b.recordedMerge(ctx, o, prs, by, func() (api.MergeResult, error) { return b.mergeReadyNow(ctx, o, prs, by) })
}

// mergeReadyNow is mergeReady once its request is recorded.
func (b *backend) mergeReadyNow(ctx context.Context, o openPR, prs pullRequests, by string) (api.MergeResult, error) {
	view, f := b.mergeAssess(ctx, o)
	if view.MarksReady {
		// mergePR re-checks it, read again after it is marked ready.
		if err := b.readyToMerge(ctx, o, f.Pull); err != nil {
			return api.MergeResult{}, err
		}
		return b.mergePR(ctx, o, prs, mergeBy{by: by})
	}
	if !view.Ready {
		why := strings.Join(view.Waits, "; ")
		if f.Base.Behind > 0 && !f.Base.MayLag && !f.Base.Asked && f.Base.Red() == "" {
			why += b.updateNote(ctx, o, prs, f.Pull, f.Base.Tip)
		}
		return api.MergeResult{}, fmt.Errorf("%w: %s's pull request #%d cannot merge: %s", api.ErrConflict, o.ticket.Key, o.ticket.PR, why)
	}
	return b.mergePR(ctx, o, prs, mergeBy{by: by})
}

// updateNote asks GitHub to merge the base into a pull request a person
// asked to merge, at the base commit tip, and says so for the refusal; it
// says what failed instead.
func (b *backend) updateNote(ctx context.Context, o openPR, prs pullRequests, p github.Pull, tip string) string {
	if p.MergeState == "dirty" {
		return ""
	}
	if err := b.askUpdate(ctx, o, prs, p, tip, askedByPerson); err != nil {
		return fmt.Sprintf("; afm could not ask GitHub to merge %s into it: %v", p.BaseRef, err)
	}
	return fmt.Sprintf("; afm asked GitHub to merge %s into it: merge again once its CI passes", p.BaseRef)
}

// epicPRs are the open afm pull requests of the epic's tickets, in build
// order: older runs first, and within a run its plan's order. A ticket's
// newest run says where it stands, so one merged or rebuilt since is left
// out.
func (b *backend) epicPRs(ctx context.Context, epic string) ([]openPR, error) {
	runs, err := b.st.EpicRuns(ctx, epic)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	return b.runsPRs(ctx, runs)
}

// runsPRs are the open afm pull requests of the runs' tickets (runs newest
// first), as epicPRs orders them. A newer run that has a ticket only
// resumed, with no pull request, does not hide an older run's open one:
// Home and Ready to merge show it, saying why it waits.
func (b *backend) runsPRs(ctx context.Context, runs []store.Run) ([]openPR, error) {
	seen := map[string]bool{}
	var out []openPR
	for _, r := range runs {
		ts, err := b.st.ListTickets(ctx, r.ID)
		if err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
		p, err := b.approvedPlan(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range ts {
			if seen[t.Key] {
				continue
			}
			seen[t.Key] = !unbuiltResume(t)
			if t.State == scheduler.StateReview && t.PR != 0 {
				out = append(out, openPR{run: r, ticket: t, plan: p})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b openPR) int {
		return cmp.Or(cmp.Compare(a.run.ID, b.run.ID), cmp.Compare(planPlace(a), planPlace(b)), strings.Compare(a.ticket.Key, b.ticket.Key))
	})
	return out, nil
}

// unbuiltResume is a ticket a run has resumed but not built, with no pull
// request of its own.
func unbuiltResume(t store.Ticket) bool {
	return t.State == scheduler.StateResumed && t.PR == 0
}

// planPlace is a ticket's place in its run's build order; one the plan
// does not order goes last.
func planPlace(o openPR) int {
	if o.plan == nil {
		return len(o.ticket.Key) << 20
	}
	if i := slices.Index(o.plan.Order, o.ticket.Key); i >= 0 {
		return i
	}
	return len(o.plan.Order)
}

// mergeView is a pull request as Ready to merge shows it, read from GitHub
// now and from the ticket's QA, review and CI events. A GitHub read that
// fails shows as what it waits on.
func (b *backend) mergeView(ctx context.Context, o openPR) api.MergePR {
	pr, _ := b.mergeAssess(ctx, o)
	return pr
}

// mergeAssess is mergeView with the facts it was read from; empty facts
// when GitHub could not be read.
func (b *backend) mergeAssess(ctx context.Context, o openPR) (api.MergePR, merge.Facts) {
	pr := api.MergePR{Ticket: o.ticket.Key, Repo: o.repo(), RunID: o.run.ID, PR: o.ticket.PR}
	f, t, err := b.lineFacts(ctx, o, &pr)
	if err != nil {
		pr.Waits = []string{"GitHub could not be read: " + err.Error()}
		return pr, merge.Facts{}
	}
	pr.Title, pr.URL, pr.MergeState, pr.Mergeable = f.Pull.Title, f.Pull.URL, f.Pull.MergeState, f.Pull.Mergeable()
	pr.CI = checksResult(f.Checks)
	r := merge.Assess(f)
	pr.Ready, pr.Waits, pr.Doing, pr.FixesRed, pr.Line = r.Ready, r.Waits, r.Doing, r.FixesRed, t.String()
	pr.MarksReady = r.MarksReady
	// One waiting its turn merges only after those ahead of it, unless a
	// person merges it ahead of them.
	pr.AheadOfOrder = t.waits() && (r.Ready || r.MarksReady)
	if t.waits() {
		pr.Ready, pr.MarksReady, pr.Waits = false, false, slices.Insert(pr.Waits, 0, t.String())
	}
	// Ready only if afm merge would merge it, as the inbox says.
	if pr.Ready {
		producer, why, skipped := b.orderWait(ctx, o)
		if why != "" {
			pr.Ready, pr.AheadOfOrder, pr.Waits = false, true, slices.Insert(pr.Waits, 0, orderWaitText(producer, why))
		}
		pr.Skipped = skipped
	}
	// Nor while afm runs a round on it.
	if pr.Running = b.runningOn(ctx, o); pr.Running != "" {
		pr.Ready, pr.MarksReady, pr.AheadOfOrder = false, false, false
		pr.Waits = slices.Insert(pr.Waits, 0, runningWait(o.ticket.Key, o.ticket.PR, pr.Running))
	}
	return pr, f
}

// mergeFacts reads what decides whether a pull request is ready, and fills
// in pr's QA and review verdicts on the way.
func (b *backend) mergeFacts(ctx context.Context, o openPR, pr *api.MergePR) (merge.Facts, error) {
	prs, err := b.cfg.PRs(o.repo())
	if err != nil {
		return merge.Facts{}, err
	}
	f := merge.Facts{Live: o.run.State == store.RunRunning}
	if f.Pull, err = prs.Pull(ctx, o.ticket.PR); err != nil {
		return merge.Facts{}, err //nolint:wrapcheck // GitHub errors name the pull request
	}
	if f.Approval, err = prs.Reviews(ctx, o.ticket.PR); err != nil {
		return merge.Facts{}, err //nolint:wrapcheck // as above
	}
	// Only GitHub's decision knows its rules want a second approval or a
	// code owner's; reviews alone cannot say.
	if f.Decision, err = prs.ReviewDecision(ctx, o.ticket.PR); err != nil {
		return merge.Facts{}, err //nolint:wrapcheck // as above
	}
	if f.Checks, err = prs.Checks(ctx, f.Pull.HeadSHA); err != nil {
		return merge.Facts{}, err //nolint:wrapcheck // as above
	}
	// Green counts only on the base as it is now; GitHub always says a
	// pull request's base, so one with none has nothing to compare.
	if f.Pull.State == github.Open && f.Pull.BaseRef != "" {
		if f.Base, err = b.readBase(ctx, o.repo(), prs, f.Pull); err != nil {
			return merge.Facts{}, err
		}
		f.Base.MayLag = f.Base.Behind > 0 && b.mayLag(ctx, o.run, o.repo(), f.Pull)
	}
	evs, err := b.st.ListSubjectEvents(ctx, o.run.ID, o.ticket.Key,
		slices.Concat(scheduler.CIEventKinds, []string{review.EventQAFindings, review.EventReviewFindings, EventBaseUpdateAsked})...)
	if err != nil {
		return merge.Facts{}, err //nolint:wrapcheck // the store says what it was doing
	}
	f.Base = withUpdates(f.Base, f.Pull.HeadSHA, evs, b.now())
	b.logLapsed(o, f)
	f.CI, f.CIRounds = scheduler.CIState(evs)
	qa, qaMust, qaShould := gateVerdict(evs, review.EventQAFindings)
	rv, rvMust, rvShould := gateVerdict(evs, review.EventReviewFindings)
	pr.QA, pr.Review, pr.ShouldFix = qa, rv, slices.Concat(qaShould, rvShould)
	f.MustFix = qaMust + rvMust
	return f, nil
}

// gateVerdict is a QA or review verdict from its last round: passed, or how
// many must-fix findings it left; empty when it never ran. It returns the
// must-fix count and the should-fix findings left for the pull request.
func gateVerdict(evs []store.Event, kind string) (string, int, []string) {
	for _, e := range slices.Backward(evs) {
		if e.Kind != kind {
			continue
		}
		must := 0
		var should []string
		for _, f := range findings(e) {
			if f.Severity == review.MustFix {
				must++
				continue
			}
			should = append(should, f.Where()+": "+f.Summary)
		}
		if must > 0 {
			return fmt.Sprintf("%d must-fix", must), must, should
		}
		return "passed", 0, should
	}
	return "", 0, nil
}

// checksResult is a pull request's CI on its head, in a word.
func checksResult(c github.Checks) string {
	switch {
	case c.Total == 0:
		return "none"
	case c.Pending > 0:
		return "running"
	case !c.Passed():
		return "failed"
	}
	return "passed"
}

// squashSubject is the subject of a squash merge of the ticket's pull
// request: the conventions' commit shape for the ticket's repo, from the
// run's approved plan or else the pack. The ticket's title is the plan's,
// or else the pull request's without the key afm added.
func (b *backend) squashSubject(ctx context.Context, o openPR, prs pullRequests) (string, error) {
	shapes := b.cfg.Pack.Git
	title := ""
	if o.plan != nil {
		shapes = laneShapes(*o.plan, b.cfg.Pack.Git)(o.repo())
		if e, ok := o.plan.Ticket(o.ticket.Key); ok {
			title = e.Title
		}
	}
	if title == "" {
		p, err := prs.Pull(ctx, o.ticket.PR)
		if err != nil {
			return "", err //nolint:wrapcheck // GitHub errors name the pull request
		}
		title = strings.TrimSuffix(p.Title, " ("+o.ticket.Key+")")
	}
	ch, err := prChange(ctx, prs, o.ticket.PR)
	if err != nil {
		return "", err
	}
	return shapes.SquashSubject(o.ticket.Key, title, o.ticket.PR, ch), nil
}

// prChange is the change pull request pr makes, its commits and files, which
// a squash subject's type and scope are read from as its title's were.
func prChange(ctx context.Context, prs pullRequests, pr int) (naming.Change, error) {
	commits, err := prs.PullCommits(ctx, pr)
	if err != nil {
		return naming.Change{}, err //nolint:wrapcheck // GitHub errors name the pull request
	}
	files, err := prs.ChangedFiles(ctx, pr)
	if err != nil {
		return naming.Change{}, err //nolint:wrapcheck // as above
	}
	return naming.Change{Commits: commits, Files: files}, nil
}

// mergePR merges a ticket's pull request with method, or the repo's own
// when empty, re-checking it as afm merge always has, and records who
// merged it. A squash takes the conventions' subject. One merged ahead of
// its merge order skips that check and records who and why.
func (b *backend) mergePR(ctx context.Context, o openPR, prs pullRequests, m mergeBy) (api.MergeResult, error) {
	method, by := m.method, m.by
	if method == "" {
		m, err := prs.MergeMethods(ctx)
		if err != nil {
			return api.MergeResult{}, apiErr(err)
		}
		if method = m.Preferred(); method == "" {
			return api.MergeResult{}, fmt.Errorf("%w: %s allows only rebase merges, which rewrite the branch's commits; afm never rebases",
				api.ErrConflict, o.repo())
		}
	}
	subject := ""
	if method == github.MethodSquash {
		var err error
		if subject, err = b.squashSubject(ctx, o, prs); err != nil {
			return api.MergeResult{}, apiErr(err)
		}
	}
	key, r := o.ticket.Key, o.run
	// A run's own done status is not recorded, so the pack's is the one
	// asked about; with no pack it is afm's default, Done.
	done := b.outsideOf(trackerDone(b.cfg.Tracker, b.cfg.Pack.Statuses.Done))
	lag, base := b.lagOf(ctx, o, prs)
	aheadOf := b.unmergedProducers(ctx, o, m)
	res, err := mergeTicket(ctx, b.st, prs, done, r, key, method, subject, b.cfg.MergeLimit, lag, b.mergeSkip(ctx, o, m))
	if errors.Is(err, merge.ErrUnknown) {
		// The error already tells the person to check the pull request; the
		// run's stream keeps that too, for whoever reads it later.
		return api.MergeResult{}, errors.Join(err, b.event(ctx, r.ID, EventOperatorMergeUnknown, key, err.Error()))
	}
	if errors.Is(err, merge.ErrBehind) {
		p, perr := prs.Pull(ctx, o.ticket.PR)
		if perr != nil {
			return api.MergeResult{}, apiErr(err)
		}
		// The tip only spares the sweep asking again for the same commit;
		// one that cannot be read leaves it to ask.
		tip, _ := prs.BranchHead(ctx, p.BaseRef)
		return api.MergeResult{}, fmt.Errorf("%w: CI on the new base: %w%s", api.ErrConflict, err, b.updateNote(ctx, o, prs, p, tip))
	}
	if err != nil {
		return api.MergeResult{}, apiErr(err)
	}
	out := api.MergeResult{Ticket: key, RunID: r.ID, PR: res.PR, Commit: res.Commit, URL: res.URL, Skipped: skippedLines(res.Skipped)}
	// The commit stays last: the tracker reads it from after " as ".
	who := ""
	if by != "" {
		who = " by " + by
	}
	err = errors.Join(b.event(ctx, r.ID, EventOperatorMerged, key, fmt.Sprintf("merged #%d (%s)%s as %s", res.PR, method, who, res.Commit)),
		b.sayMergedBehind(ctx, r, key, base, res), b.recordAhead(ctx, o, m, aheadOf), b.recordSurfaces(ctx, o, prs))
	// afm watches the base it merged into from now on, and brings the
	// repo's other pull requests up to date with it.
	if p, perr := prs.Pull(ctx, o.ticket.PR); perr == nil {
		b.watchBase(ctx, r, key, o.repo(), p)
		b.updateOthers(ctx, o, prs, p, out)
	}
	return out, err
}

// findings decodes a QA or review event's findings; a body that does not
// decode has none.
func findings(e store.Event) []review.Finding {
	var r review.Recorded
	if json.Unmarshal([]byte(e.Body), &r) != nil {
		return nil
	}
	return r.Findings
}
