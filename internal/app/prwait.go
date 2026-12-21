package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/codeowners"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/notify"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventReviewersAsked is afm asking reviewers for a pull request that
// waited too long on review; its body says whom.
const EventReviewersAsked = "reviewers_asked"

// defaultReviewWait is how long review stays required before afm asks
// reviewers, when neither the run, its project nor the pack says.
const defaultReviewWait = 2 * time.Hour

// prWait is what a ticket's pull request waits on a person for now, as
// recorded: rec says the kind, since when and whom afm asked. pull is the
// pull request as GitHub has it (only its number and link for a held
// ticket), review GitHub's review decision holding it, if any, and
// dismissed those whose approval GitHub dismissed, as a push does.
// readyable is a draft whose CI passed with no must-fix open, which the
// sweep marks ready for review. green is since when an open draft's CI has
// passed on its head, zero while it has not; wasStuck says afm already
// told of it as stuck on that head.
type prWait struct {
	o         openPR
	rec       store.PRWait
	pull      github.Pull
	review    string
	dismissed []string
	readyable bool
	green     time.Time
	wasStuck  bool
}

// prURL is a pull request's page, for one afm did not read from GitHub.
func prURL(repo string, pr int) string { return fmt.Sprintf("https://github.com/%s/pull/%d", repo, pr) }

// reviewWait reads GitHub for an open pull request in review and records
// what it waits on: ready to merge, blocked on review with nothing for the
// builder to do, or nothing. A review blocked while CI has not passed on
// its head, or afm's QA or review left a must-fix, waits on CI instead:
// people approve what they are shown at once, so code that fails CI is
// not put to them. A draft waits on CI too, until the sweep marks it ready
// for review; reading it here marks nothing. One afm is bringing up to
// date with its base waits on CI, saying so. One waiting its turn in its
// repo's merge line waits on that, on no person. ok is false when nothing
// waits.
func (b *backend) reviewWait(ctx context.Context, o openPR) (prWait, bool, error) {
	f, t, err := b.lineFacts(ctx, o, &api.MergePR{})
	if err != nil {
		return prWait{}, false, err
	}
	return b.waitOn(ctx, o, f, t)
}

// sweepWait is reviewWait as the sweep does it: a pull request whose CI
// ran on an older base is first brought up to date (updateStale), unless
// it waits its turn, so CI runs again only for the next in line.
func (b *backend) sweepWait(ctx context.Context, o openPR) (prWait, bool, error) {
	f, t, err := b.lineFacts(ctx, o, &api.MergePR{})
	if err != nil {
		return prWait{}, false, err
	}
	if !t.waits() {
		f.Base = b.updateStale(ctx, o, f)
	}
	return b.waitOn(ctx, o, f, t)
}

// lineFacts is mergeFacts with the pull request's turn in its repo's merge
// line, read only while it is open.
func (b *backend) lineFacts(ctx context.Context, o openPR, pr *api.MergePR) (merge.Facts, turn, error) {
	f, err := b.mergeFacts(ctx, o, pr)
	if err != nil || f.Pull.State != github.Open {
		return f, turn{}, err
	}
	return f, b.turnOf(ctx, o, f.Pull.BaseRef), nil
}

// waitOn records what a pull request waits on, read as f, with its turn t.
// The run's own verdict that CI passed on the head settles CI as GitHub's
// checks passing does: GitHub's read may count a check the run ignores, or
// lag. An open draft always records what it waits on, so none is left with
// no next step, and one green for draftGreenLimit that is still not
// readyable waits on a person (see noteStuck).
func (b *backend) waitOn(ctx context.Context, o openPR, f merge.Facts, t turn) (prWait, bool, error) {
	r := merge.Assess(f)
	g := b.greenOf(ctx, o, f)
	settled := !t.waits() && (len(r.Unsettled) == 0 || g.byRun && settledWhenGreen(f))
	draft := f.Pull.State == github.Open && f.Pull.Draft
	kind, waits := "", ""
	switch {
	case t.circular:
		// Only a person can break it: it waits on them, whatever else
		// holds the draft back.
		w := prWait{o: o, pull: f.Pull, review: r.Review, dismissed: f.Approval.Dismissed}
		return b.note(ctx, w, f.Pull.HeadSHA, store.PRWaitCircular, t.String())
	case t.waits():
		kind, waits = store.PRWaitCI, t.String()
	case r.Ready && !f.Pull.Draft:
		// Ready only if afm merge would merge it: its order is checked as
		// afm merge checks it.
		producer, why, skipped := b.orderWait(ctx, o)
		kind, waits = store.PRWaitReady, readyText(skipped)
		if why != "" {
			kind, waits = store.PRWaitOrder, orderWaitText(producer, why)
		}
	case heldByRedBase(f, r):
		kind, waits = store.PRWaitCI, redFirst(f.Base.Red(), r.Waits)
	case r.Updating:
		kind, waits = store.PRWaitCI, strings.Join(r.Unsettled, "; ")+"; afm is "+r.Doing
	case draft && !settled:
		kind, waits = store.PRWaitCI, strings.Join(r.Unsettled, "; ")
	case draft:
		kind, waits = store.PRWaitCI, "CI passed and afm's review is clean: afm marks it ready for review"
	case r.Review != "" && !settled:
		kind, waits = store.PRWaitCI, strings.Join(r.Unsettled, "; ")
	case r.Review != "":
		kind, waits = store.PRWaitReview, strings.Join(r.Waits, "; ")
	}
	// Assess leaves a closed or merged pull request nothing unsettled, so
	// only an open draft is readyable.
	w := prWait{o: o, pull: f.Pull, review: r.Review, dismissed: f.Approval.Dismissed, readyable: draft && settled}
	if draft && g.green() {
		w.green, w.wasStuck = g.since, g.wasStuck
	}
	switch {
	case !w.readyable && w.stuck(b.now()):
		return b.noteStuck(ctx, w, f.Pull.HeadSHA, waits)
	case w.wasStuck:
		// Readyable, but GitHub refused to mark it ready: it stays stuck,
		// saying so, until a sweep marks it ready.
		return b.note(ctx, w, f.Pull.HeadSHA, store.PRWaitStuck, g.stuckWhy)
	}
	return b.note(ctx, w, f.Pull.HeadSHA, kind, waits)
}

// heldByRedBase reports an open, approved pull request that waits only for
// its base to be green again. That needs no person, so it waits on CI,
// naming the base, rather than on nothing.
func heldByRedBase(f merge.Facts, r merge.Readiness) bool {
	return f.Pull.State == github.Open && !f.Pull.Draft && r.Review == "" && f.Base.Red() != "" && !r.FixesRed
}

// redFirst is waits in a sentence, the red base's first: nothing else
// moves until it is green.
func redFirst(red string, waits []string) string {
	rest := slices.DeleteFunc(slices.Clone(waits), func(w string) bool { return w == red })
	return strings.Join(slices.Insert(rest, 0, red), "; ")
}

// heldWait records that a held ticket's pull request waits on a person.
func (b *backend) heldWait(ctx context.Context, o openPR, why string) (prWait, error) {
	pull := github.Pull{Number: o.ticket.PR, URL: prURL(o.repo(), o.ticket.PR)}
	w, _, err := b.note(ctx, prWait{o: o, pull: pull}, "", store.PRWaitHeld, why)
	return w, err
}

// note records the wait on head, "" when not read; a new head starts the
// wait anew, so a pull request pushed to is told of again.
// What GitHub said of the pull request is kept with it, so pages answer
// from the store (storedWait).
func (b *backend) note(ctx context.Context, w prWait, head, kind, waits string) (prWait, bool, error) {
	read := store.PRRead{Review: w.review, Dismissed: w.dismissed, Title: w.pull.Title, URL: w.pull.URL,
		Draft: w.pull.State == github.Open && w.pull.Draft}
	rec, err := b.st.NotePRWaitRead(ctx, w.o.run.ID, w.o.ticket.Key, w.o.ticket.PR, head, kind, waits, read)
	if err != nil {
		return prWait{}, false, err //nolint:wrapcheck // the store says what it was doing
	}
	w.rec = rec
	return w, kind != "", nil
}

// storedWait is o's wait as afm last recorded it, with what GitHub said of
// its pull request then; ok is false when nothing is recorded for its pull
// request now.
func storedWait(o openPR, rec store.PRWait) (prWait, bool) {
	if rec.Kind == "" || rec.PR != o.ticket.PR {
		return prWait{}, false
	}
	pull := github.Pull{Number: rec.PR, URL: cmp.Or(rec.Read.URL, prURL(o.repo(), rec.PR)), Title: rec.Read.Title}
	return prWait{o: o, rec: rec, pull: pull, review: rec.Read.Review, dismissed: rec.Read.Dismissed}, true
}

// text is the wait in a sentence, as the inbox and the webhook say it.
func (w prWait) text() string {
	pr, key := w.o.ticket.PR, w.o.ticket.Key
	var s string
	switch w.rec.Kind {
	case store.PRWaitReady:
		s = fmt.Sprintf("pull request #%d is ready to merge: afm merge %s", pr, key)
	case store.PRWaitReview:
		s = fmt.Sprintf("pull request #%d waits on review: %s", pr, w.rec.Waits)
		if len(w.dismissed) > 0 && w.review == merge.ReviewRequired {
			s = fmt.Sprintf("pull request #%d needs approving again: the approval by %s was dismissed when it was pushed to; waits on review: %s",
				pr, strings.Join(w.dismissed, ", "), w.rec.Waits)
		}
	case store.PRWaitCI:
		s = fmt.Sprintf("pull request #%d waits on CI and afm's checks before anyone is asked to approve it: %s", pr, w.rec.Waits)
	case store.PRWaitStuck:
		s = fmt.Sprintf("pull request #%d %s", pr, w.rec.Waits)
	case store.PRWaitOrder:
		s = fmt.Sprintf("pull request #%d is not ready to merge: it %s", pr, w.rec.Waits)
	default:
		s = fmt.Sprintf("pull request #%d waits: %s", pr, w.rec.Waits)
	}
	switch {
	case w.rec.AskedAt.IsZero():
	case len(w.rec.Asked) == 0:
		s += "; afm found no one to ask to review it: add CODEOWNERS, or reviewers to the pack's [review] or the project"
	default:
		s += "; afm asked " + strings.Join(w.rec.Asked, ", ") + " to review it"
	}
	return s
}

// withWait gives an inbox item the wait's link, since when and whom afm
// asked.
func (w prWait) withWait(it api.InboxItem) api.InboxItem {
	it.URL, it.Asked = w.pull.URL, w.rec.Asked
	since := w.rec.Since
	it.Since = &since
	if !w.rec.AskedAt.IsZero() {
		at := w.rec.AskedAt
		it.AskedAt = &at
	}
	return it
}

// item is the wait of a pull request in review as an inbox item.
func (w prWait) item() api.InboxItem {
	kind := "merge"
	switch w.rec.Kind {
	case store.PRWaitReview:
		kind = "review"
	case store.PRWaitCI:
		kind = "ci"
	case store.PRWaitStuck:
		kind = "stuck"
	case store.PRWaitCircular:
		kind = "circular"
	case store.PRWaitOrder:
		// As the merge line's order waits are: the feed reads it as an
		// order wait by its reason (inOrder), and no client needs a new
		// kind.
		kind = "ci"
	}
	k := w.o.ticket.Key
	text := w.text()
	if w.forApproval() {
		text = "approve " + w.pull.URL + ": " + text
	}
	return w.withWait(api.InboxItem{Kind: kind, Subject: k, RunID: w.o.run.ID, Ticket: k, PR: w.o.ticket.PR, Reason: w.rec.Waits, Text: text})
}

// need is the wait as a needs-me item.
func (w prWait) need() api.NeedItem {
	kind := api.NeedMerge
	switch w.rec.Kind {
	case store.PRWaitReview:
		kind = api.NeedReview
	case store.PRWaitHeld, store.PRWaitStuck, store.PRWaitCircular:
		kind = api.NeedHeld
	}
	since := w.rec.Since
	text := w.rec.Waits
	if kind == api.NeedMerge {
		text = cmp.Or(w.pull.Title, fmt.Sprintf("pull request #%d", w.o.ticket.PR))
	}
	return api.NeedItem{Kind: kind, Count: 1, Run: w.o.run.ID, Ticket: w.o.ticket.Key, PR: w.o.ticket.PR, URL: w.pull.URL,
		Since: &since, Asked: w.rec.Asked, Text: text}
}

// reviewSettings are how afm chases run r's waiting pull requests: the
// run's own options first, then its project's as they are now, then its
// pack's [review], then afm's default wait.
func (b *backend) reviewSettings(ctx context.Context, r store.Run) (pack.Review, error) {
	var o api.RunOptions
	rs, err := b.st.RunStart(ctx, r.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return pack.Review{}, err //nolint:wrapcheck // the store says what it was doing
	default:
		if err := json.Unmarshal([]byte(rs.Options), &o); err != nil {
			return pack.Review{}, fmt.Errorf("read run %d's options: %w", r.ID, err)
		}
	}
	var proj api.RunOptions
	packDir := o.Pack
	if o.ProjectName != "" {
		if sp, err := b.st.GetProject(ctx, o.ProjectName); err == nil {
			if p, err := toProject(sp); err == nil {
				proj, packDir = p.Options, cmp.Or(packDir, p.Pack)
			}
		}
	}
	p, err := b.packOf(ctx, packDir)
	if err != nil {
		return pack.Review{}, err
	}
	return pack.Review{
		Wait:       cmp.Or(o.ReviewWait, proj.ReviewWait, p.Review.Wait, defaultReviewWait),
		Reviewers:  firstList(o.AskReviewers, proj.AskReviewers, p.Review.Reviewers),
		Webhook:    cmp.Or(o.Webhook, proj.Webhook, p.Review.Webhook),
		MergeOrder: cmp.Or(o.MergeOrder, proj.MergeOrder, p.Review.MergeOrder),
		// Only the pack says it: it follows the repos' branch rules, not the run.
		UpdateBranch: p.Review.UpdateBranch,
	}, nil
}

// firstList is the first of lists that is not empty.
func firstList(lists ...[]string) []string {
	for _, l := range lists {
		if len(l) > 0 {
			return l
		}
	}
	return nil
}

// watchPRs is the sweep's look at every pull request waiting on a person:
// it records what each waits on, clears what no longer does, tells the
// webhook of each new wait, and asks reviewers for one still waiting on
// its first review after the wait. A ticket counts in its newest run.
func (b *backend) watchPRs(ctx context.Context) error {
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	slices.SortFunc(runs, func(x, y store.Run) int { return cmp.Compare(y.ID, x.ID) })
	reps, err := readRepairs(ctx, b.st)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var errs []error
	for _, r := range runs {
		if err := b.sayReordered(ctx, r); err != nil {
			errs = append(errs, fmt.Errorf("run %d: %w", r.ID, err))
		}
		if err := b.watchRun(ctx, r, seen, reps); err != nil {
			errs = append(errs, fmt.Errorf("run %d: %w", r.ID, err))
		}
	}
	return errors.Join(errs...)
}

// reps are afm's repairs of red bases: while one's fix ticket is not yet
// posted for approval, no other pull request of its repo is.
func (b *backend) watchRun(ctx context.Context, r store.Run, seen map[string]bool, reps []baseRepair) error {
	tickets, err := b.st.ListTickets(ctx, r.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	recorded, err := b.st.PRWaits(ctx, r.ID)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	var waits []prWait
	var errs []error
	for _, t := range tickets {
		newest := !seen[t.Key]
		seen[t.Key] = true
		w, ok, err := b.watchTicket(ctx, r, t, newest)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", t.Key, err))
		case ok:
			waits = append(waits, w)
		case recorded[t.Key].Kind != "":
			if _, err := b.st.NotePRWait(ctx, r.ID, t.Key, t.PR, "", ""); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if len(waits) == 0 {
		return errors.Join(errs...)
	}
	set, err := b.reviewSettings(ctx, r)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, w := range waits {
		if !w.chased() {
			continue
		}
		if err := b.chase(ctx, w, set, !b.behindFix(ctx, reps, w)); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", w.o.ticket.Key, err))
		}
	}
	return errors.Join(errs...)
}

// watchTicket records what a ticket's pull request waits on now; ok is
// false when nothing does, which includes a ticket a newer run took up.
func (b *backend) watchTicket(ctx context.Context, r store.Run, t store.Ticket, newest bool) (prWait, bool, error) {
	if !newest || t.PR == 0 {
		return prWait{}, false, nil
	}
	p, err := b.approvedPlan(ctx, r.ID)
	if err != nil {
		return prWait{}, false, err
	}
	o := openPR{run: r, ticket: t, plan: p}
	switch t.State {
	case scheduler.StateReview:
		w, ok, err := b.sweepWait(ctx, o)
		if err != nil || !w.readyable {
			return w, ok, err
		}
		if err := b.markReady(ctx, w); err != nil {
			return b.readyRefused(ctx, w, ok, err)
		}
		return b.reviewWait(ctx, o)
	case scheduler.StateHeld:
		why, shown, err := b.heldWhy(ctx, o)
		if err != nil || !shown {
			return prWait{}, false, err
		}
		w, err := b.heldWait(ctx, o, why)
		return w, err == nil, err
	}
	return prWait{}, false, nil
}

// heldWhy is why a held ticket is held, as the inbox says it; shown is
// false once its item left the inbox.
func (b *backend) heldWhy(ctx context.Context, o openPR) (string, bool, error) {
	cleared, err := b.st.HeldCleared(ctx, o.run.ID)
	if err != nil {
		return "", false, err //nolint:wrapcheck // the store says what it was doing
	}
	if _, gone := cleared[o.ticket.Key]; gone {
		return "", false, nil
	}
	evs, err := b.st.ListSubjectEvents(ctx, o.run.ID, o.ticket.Key, heldKinds...)
	if err != nil {
		return "", false, err //nolint:wrapcheck // as above
	}
	return held(o.ticket, evs, o.plan).Reason, true, nil
}

// chase tells the webhook of an approval wait it was not told of, then asks
// reviewers for a pull request still waiting on its first review once the
// wait is over. post is false while a fix ticket goes first, which holds
// the webhook back.
func (b *backend) chase(ctx context.Context, w prWait, set pack.Review, post bool) error {
	var errs []error
	if w.review == merge.ReviewRequired && b.askDue(ctx, w, set.Wait) {
		asked, err := b.askReviewers(ctx, w, set.Reviewers)
		if err != nil {
			errs = append(errs, err)
		} else {
			w = asked
		}
	}
	if post && set.Webhook != "" && !w.rec.Notified && w.forApproval() {
		b.tell(ctx, w, set.Webhook)
	}
	return errors.Join(errs...)
}

// askDue is whether reviewers are asked now: the first time once the wait
// has passed since the pull request began waiting, and again each time it
// passes since they were last asked while the operator's switch to ask
// again is on.
func (b *backend) askDue(ctx context.Context, w prWait, wait time.Duration) bool {
	if w.rec.AskedAt.IsZero() {
		return !b.now().Before(w.rec.Since.Add(wait))
	}
	return !b.now().Before(w.rec.AskedAt.Add(wait)) && switchOn(ctx, b.st, api.SwitchReask)
}

// chased is whether the sweep chases the wait. A wait on CI is on no
// person: no one is told or asked of it. A stuck draft, and one in a
// circular wait, is in the inbox; no reviewer is asked for a draft, nor
// for one waiting for another ticket to merge first.
func (w prWait) chased() bool {
	return !slices.Contains([]string{store.PRWaitCI, store.PRWaitStuck, store.PRWaitCircular, store.PRWaitOrder}, w.rec.Kind)
}

// forApproval is whether the wait asks a person to approve the pull
// request on GitHub, the only wait the webhook is told of: its space is
// for approvals, and every other wait (ready to merge, held, changes
// requested) stays in the inbox. A wait on CI or a must-fix is never one.
func (w prWait) forApproval() bool {
	return w.rec.Kind == store.PRWaitReview && w.review == merge.ReviewRequired
}

// tell queues the wait for the webhook and returns at once, so a slow or
// refusing webhook holds up no polling. Once posted the wait is marked
// told; a post that failed is logged and the next sweep queues it again.
func (b *backend) tell(ctx context.Context, w prWait, hook string) {
	run, key, pr, kind := w.o.run.ID, w.o.ticket.Key, w.o.ticket.PR, w.rec.Kind
	b.hooks.Send(ctx, notify.Message{
		Hook: hook,
		Key:  fmt.Sprintf("%d/%s/%d/%s/%s", run, key, pr, kind, w.rec.Head),
		Text: fmt.Sprintf("afm: %s: %s %s", key, w.text(), w.pull.URL),
		Done: func(err error) {
			if err == nil {
				// A post the webhook took is recorded even as the server stops.
				err = b.st.MarkPRWaitNotified(context.WithoutCancel(ctx), run, key, pr, kind)
			}
			if err != nil && !errors.Is(err, context.Canceled) {
				b.cfg.Log.Warn("tell the webhook of a pull request waiting on a person", "run", run, "ticket", key, "pr", pr, "err", err)
			}
		},
	})
}

// askReviewers asks the CODEOWNERS of the pull request's files, else
// listed, to review it, never its author, and records whom, once per pull
// request. With no one to ask it records that, so the inbox says so.
func (b *backend) askReviewers(ctx context.Context, w prWait, listed []string) (prWait, error) {
	prs, err := b.cfg.PRs(w.o.repo())
	if err != nil {
		return w, err
	}
	who, err := owners(ctx, prs, w.pull)
	if err != nil {
		return w, err
	}
	if len(who) == 0 {
		who = listed
	}
	var asked []string
	for _, o := range who {
		o = strings.TrimPrefix(o, "@")
		if o != "" && !strings.EqualFold(o, w.pull.Author) && !slices.Contains(asked, o) {
			asked = append(asked, o)
		}
	}
	users, teams := codeowners.Split(asked)
	// Emails cannot be asked, so whom it asked is who Split kept.
	asked = slices.DeleteFunc(asked, func(o string) bool { return strings.Contains(o, "@") })
	if err := prs.RequestReviewers(ctx, w.pull.Number, users, teams); err != nil {
		return w, err //nolint:wrapcheck // GitHub errors name the pull request
	}
	now := b.now()
	set, err := b.st.MarkPRWaitAskedAt(ctx, w.o.run.ID, w.o.ticket.Key, w.o.ticket.PR, asked, w.rec.AskedAt, now)
	if err != nil || !set {
		return w, err //nolint:wrapcheck // the store says what it was doing
	}
	w.rec.Asked, w.rec.AskedAt = asked, now
	b.cfg.Log.Info("asked reviewers for a pull request waiting on review", "run", w.o.run.ID, "ticket", w.o.ticket.Key,
		"pr", w.pull.Number, "asked", asked)
	return w, b.event(ctx, w.o.run.ID, EventReviewersAsked, w.o.ticket.Key,
		fmt.Sprintf("asked %s to review #%d after it waited on review", cmp.Or(strings.Join(asked, ", "), "no one"), w.pull.Number))
}

// owners are the CODEOWNERS of the pull request's files, read on its base.
func owners(ctx context.Context, prs pullRequests, pull github.Pull) ([]string, error) {
	text, found, err := prs.CodeOwners(ctx, pull.BaseRef)
	if err != nil || !found {
		return nil, err //nolint:wrapcheck // GitHub errors say what they read
	}
	files, err := prs.ChangedFiles(ctx, pull.Number)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return codeowners.Parse(text).Owners(files), nil
}
