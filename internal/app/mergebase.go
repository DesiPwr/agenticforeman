package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventBaseUpdateAsked is afm asking GitHub to merge the base into a
// ticket's pull request, so its CI runs on a head that holds the base's
// tip. The body is a baseUpdate.
const EventBaseUpdateAsked = "base_update_asked"

// baseUpdate is an EventBaseUpdateAsked body: the pull request, the head
// afm asked at, its base, the base commit it asked for (empty in events
// recorded by older versions) and why it asked, in words.
type baseUpdate struct {
	PR    int    `json:"pr"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Tip   string `json:"tip,omitempty"`
	After string `json:"after"`
}

// updateWait is how long afm waits for GitHub to merge the base into a pull
// request it asked to bring up to date. GitHub may accept the request and
// never do it, so afm logs the request as failed once it lapses and asks
// again, rather than saying it is updating the branch for ever.
// The update check looks every updateCheck, so a lapse is logged within
// five minutes of asking, not at the sweep after next.
const (
	updateWait  = 4*time.Minute + 30*time.Second
	updateCheck = 30 * time.Second
)

// lapseLog remembers the base updates already logged as lapsed, or read
// once lapsed, each by its request, so each is logged and read once.
type lapseLog struct {
	mu   sync.Mutex
	seen map[string]bool
}

// first marks key seen and says whether it was not before.
func (l *lapseLog) first(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen[key] {
		return false
	}
	if l.seen == nil {
		l.seen = map[string]bool{}
	}
	l.seen[key] = true
	return true
}

// updateKey names one request to bring a ticket's pull request up to date.
func updateKey(o openPR, at time.Time) string {
	return fmt.Sprintf("%d/%s/%d", o.run.ID, o.ticket.Key, at.UnixNano())
}

// logLapsed logs f's lapsed base update as failed, with the reason, once.
// Ready to merge and status say afm logged it, so it is logged as soon as
// any read finds it lapsed.
func (b *backend) logLapsed(o openPR, f merge.Facts) {
	if !f.Base.Lapsed || !b.lapsed.first("log/"+updateKey(o, f.Base.AskedAt)) {
		return
	}
	b.cfg.Log.Warn("branch update failed", "ticket", o.ticket.Key, "pr", o.ticket.PR,
		"reason", lapsedReason(f), "next", "afm asks GitHub again at its next sweep")
}

// startUpdateChecks runs checkUpdates every interval until the returned
// stop is called, which returns once the check in progress has ended.
func (b *backend) startUpdateChecks(ctx context.Context, every time.Duration) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				b.checkUpdates(ctx)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// checkUpdates reads each open pull request whose last base update afm
// asked for at least updateWait ago, once per request, so one GitHub has
// not made is logged as failed (logLapsed) within five minutes of asking.
// Requests younger than that cost no GitHub call.
func (b *backend) checkUpdates(ctx context.Context) {
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		b.cfg.Log.Warn("list the runs for the branch updates to check", "err", err)
		return
	}
	open, err := b.runsPRs(ctx, runs)
	if err != nil {
		b.cfg.Log.Warn("list the pull requests for the branch updates to check", "err", err)
		return
	}
	for _, o := range open {
		if ctx.Err() != nil {
			return
		}
		at, ok := b.lastUpdate(ctx, o)
		if !ok || b.now().Sub(at) < updateWait || !b.lapsed.first("read/"+updateKey(o, at)) {
			continue
		}
		if _, err := b.mergeFacts(ctx, o, &api.MergePR{}); err != nil {
			b.cfg.Log.Warn("check a branch update", "ticket", o.ticket.Key, "pr", o.ticket.PR, "err", err)
		}
	}
}

// lastUpdate is when afm last asked GitHub to bring o's pull request up to
// date; ok is false when it never did.
func (b *backend) lastUpdate(ctx context.Context, o openPR) (time.Time, bool) {
	evs, err := b.st.ListSubjectEvents(ctx, o.run.ID, o.ticket.Key, EventBaseUpdateAsked)
	if err != nil || len(evs) == 0 {
		return time.Time{}, false
	}
	return evs[len(evs)-1].CreatedAt, true
}

// askedByPerson is why afm brought a pull request up to date when a person
// asked to merge it and its CI had run on an older base.
const askedByPerson = "you asked afm to merge it"

// withUpdates fills in b from the ticket's last base update: why afm
// asked, the base commit it asked for, and whether GitHub has yet to act on
// it (the head is still the one afm asked at), or let it lapse, not acting
// within updateWait of now.
func withUpdates(b merge.Base, head string, evs []store.Event, now time.Time) merge.Base {
	for _, e := range slices.Backward(evs) {
		if e.Kind != EventBaseUpdateAsked {
			continue
		}
		var u baseUpdate
		if json.Unmarshal([]byte(e.Body), &u) != nil {
			continue
		}
		b.Update, b.UpdateTip, b.Asked, b.AskedAt = u.After, u.Tip, u.Head == head, e.CreatedAt
		if b.Asked && now.Sub(e.CreatedAt) >= updateWait {
			b.Asked, b.Lapsed = false, true
		}
		return b
	}
	return b
}

// readBase reads where an open pull request's base stands and, when it is
// red, names the afm merge that turned it red.
func (b *backend) readBase(ctx context.Context, repo string, prs pullRequests, p github.Pull) (merge.Base, error) {
	base, err := merge.ReadBase(ctx, prs, p)
	if err != nil {
		return merge.Base{}, err //nolint:wrapcheck // ReadBase says what it read
	}
	if base.Red() != "" {
		base.RedAfter = b.redAfter(ctx, repo, base.Tip)
	}
	return base, nil
}

// baseRed is the notice that repo's base branch ref is red, "" while it is
// green, running or cannot be read.
func (b *backend) baseRed(ctx context.Context, repo, ref string, prs pullRequests) string {
	base, ok := b.baseTip(ctx, repo, ref, prs)
	if !ok || base.Red() == "" {
		return ""
	}
	base.RedAfter = b.redAfter(ctx, repo, base.Tip)
	return base.Red()
}

// baseTip reads repo's base branch ref at its tip with the tip's CI; false
// when either cannot be read, which is logged.
func (b *backend) baseTip(ctx context.Context, repo, ref string, prs pullRequests) (merge.Base, bool) {
	tip, err := prs.BranchHead(ctx, ref)
	if err != nil {
		b.cfg.Log.Warn("read the base branch", "repo", repo, "base", ref, "err", err)
		return merge.Base{}, false
	}
	checks, err := prs.BaseChecks(ctx, tip)
	if err != nil {
		b.cfg.Log.Warn("read the base branch's CI", "repo", repo, "base", ref, "err", err)
		return merge.Base{}, false
	}
	b.logIgnored(repo, ref, tip, checks)
	return merge.Base{Ref: ref, Tip: tip, Checks: checks}, true
}

// logIgnored logs the runs on a base's tip that no push or merge queue
// started, which afm leaves out of whether it is red.
func (b *backend) logIgnored(repo, ref, tip string, checks github.Checks) {
	if len(checks.Ignored) > 0 {
		b.cfg.Log.Debug("left runs no push started out of the base's CI", "repo", repo, "base", ref, "tip", tip, "runs", checks.Ignored)
	}
}

// baseNotice is the inbox notice of repo's base branch ref: red, naming
// the afm merge that turned it red, or cancelled, blaming no merge. False
// while it is green, running or cannot be read.
func (b *backend) baseNotice(ctx context.Context, repo, ref string, prs pullRequests) (api.InboxItem, bool) {
	base, ok := b.baseTip(ctx, repo, ref, prs)
	switch {
	case !ok:
		return api.InboxItem{}, false
	case base.Red() != "":
		base.RedAfter = b.redAfter(ctx, repo, base.Tip)
		return api.InboxItem{Kind: api.InboxBaseRed, Subject: repo, Text: base.Red()}, true
	case base.Cancelled() != "":
		return api.InboxItem{Kind: api.InboxBaseCancelled, Subject: repo, Text: base.Cancelled()}, true
	}
	return api.InboxItem{}, false
}

// afmMerge is a merge afm made, read back from its event.
type afmMerge struct {
	id     int64
	run    int64 // the run whose ticket it was
	ticket string
	pr     int
	commit string
}

func (m afmMerge) String() string { return fmt.Sprintf("%s #%d as %s", m.ticket, m.pr, m.commit) }

// redAfter names the afm merge that turned repo's base red at tip: the one
// whose commit tip is, or else afm's last merge into repo, said as such. It
// is empty when afm merged nothing into repo, or its runs cannot be read.
func (b *backend) redAfter(ctx context.Context, repo, tip string) string {
	merges, err := b.afmMerges(ctx, repo)
	if err != nil {
		b.cfg.Log.Warn("read afm's merges", "repo", repo, "err", err)
		return ""
	}
	if i := slices.IndexFunc(merges, func(m afmMerge) bool { return m.commit == tip }); i >= 0 {
		return "after afm merged " + merges[i].String()
	}
	if len(merges) == 0 {
		return ""
	}
	return "(afm's last merge into it was " + slices.MaxFunc(merges, func(a, c afmMerge) int { return int(a.id - c.id) }).String() + ")"
}

// afmMerges are the merges afm made into repo, across every run.
func (b *backend) afmMerges(ctx context.Context, repo string) ([]afmMerge, error) {
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	var out []afmMerge
	for _, r := range runs {
		evs, err := b.st.ListKindEvents(ctx, r.ID, EventOperatorMerged)
		if err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
		for _, e := range evs {
			m, ok := parseMerged(e)
			if !ok {
				continue
			}
			t, err := b.st.GetTicket(ctx, r.ID, e.Subject)
			if err != nil || !strings.EqualFold(ticketRepo(r, t), repo) {
				continue
			}
			m.run = r.ID
			out = append(out, m)
		}
	}
	return out, nil
}

// parseMerged reads an EventOperatorMerged body, "merged #8 (squash) by
// naresh as mh8": the commit is last, after " as ".
func parseMerged(e store.Event) (afmMerge, bool) {
	rest, ok := strings.CutPrefix(e.Body, "merged #")
	i := strings.LastIndex(e.Body, " as ")
	if !ok || i < 0 {
		return afmMerge{}, false
	}
	num, _, _ := strings.Cut(rest, " ")
	pr, err := strconv.Atoi(num)
	if err != nil {
		return afmMerge{}, false
	}
	return afmMerge{id: e.ID, ticket: e.Subject, pr: pr, commit: e.Body[i+len(" as "):]}, true
}

// askUpdate asks GitHub to merge the base, at commit tip, into an open pull
// request at the head afm checked, and records why, so Ready to merge says
// what it waits for. A pull request in conflict is left to the run's base
// merge, which resolves conflicts; GitHub cannot.
func (b *backend) askUpdate(ctx context.Context, o openPR, prs pullRequests, p github.Pull, tip, after string) error {
	if p.State != github.Open || p.MergeState == "dirty" {
		return nil
	}
	if err := prs.UpdateBranch(ctx, p.Number, p.HeadSHA); err != nil {
		return err //nolint:wrapcheck // GitHub errors name the pull request
	}
	body, err := json.Marshal(baseUpdate{PR: p.Number, Head: p.HeadSHA, Base: p.BaseRef, Tip: tip, After: after})
	if err != nil {
		return fmt.Errorf("record the base update: %w", err)
	}
	b.cfg.Log.Info("asked GitHub to merge the base into a pull request", "ticket", o.ticket.Key, "pr", p.Number, "base", p.BaseRef,
		"after", after)
	return b.event(ctx, o.run.ID, EventBaseUpdateAsked, o.ticket.Key, string(body))
}

// updateOthers is what follows afm merging a pull request: every other
// open afm pull request into the same base of that repo, in any run, now
// holds CI that ran on the old base, so afm asks GitHub to merge the new
// base into each. Each then waits for its CI on the new base before it is
// ready. One waiting its turn in a merge line is left until its turn, when
// the sweep brings it up to date, and one that may lag its base (mayLag) is
// left as it is. A failure is logged; the merge itself has happened.
func (b *backend) updateOthers(ctx context.Context, merged openPR, prs pullRequests, p github.Pull, res api.MergeResult) {
	if p.BaseRef == "" {
		return
	}
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		b.cfg.Log.Warn("list the pull requests to bring up to date", "err", err)
		return
	}
	open, err := b.runsPRs(ctx, runs)
	if err != nil {
		b.cfg.Log.Warn("list the pull requests to bring up to date", "err", err)
		return
	}
	after := fmt.Sprintf("%s #%d merged as %s", merged.ticket.Key, res.PR, res.Commit)
	for _, o := range open {
		if o.ticket.Key == merged.ticket.Key || !strings.EqualFold(o.repo(), merged.repo()) || o.ticket.State != scheduler.StateReview {
			continue
		}
		other, err := prs.Pull(ctx, o.ticket.PR)
		if err == nil && other.BaseRef == p.BaseRef && !b.turnOf(ctx, o, other.BaseRef).waits() && !b.mayLag(ctx, o.run, o.repo(), other) {
			err = b.askUpdate(ctx, o, prs, other, res.Commit, after)
		}
		if err != nil {
			b.cfg.Log.Warn("bring a pull request up to date with its base", "ticket", o.ticket.Key, "pr", o.ticket.PR, "err", err)
		}
	}
}

// updateStale is the sweep's half of keeping pull requests on their base:
// one whose CI ran on an older base is brought up to date whoever moved
// the base (a person merging on GitHub, another tool), not only after an
// afm merge, once per base commit. It returns f's base as it
// stands after asking; a failure is logged and asked again next sweep.
func (b *backend) updateStale(ctx context.Context, o openPR, f merge.Facts) merge.Base {
	if f.Pull.State != github.Open || f.Pull.MergeState == "dirty" || !f.Base.Stale() {
		return f.Base
	}
	prs, err := b.cfg.PRs(o.repo())
	if err == nil {
		after := fmt.Sprintf("%s moved on to %s", f.Base.Ref, shortSHA(f.Base.Tip))
		if err = b.askUpdate(ctx, o, prs, f.Pull, f.Base.Tip, after); err == nil {
			f.Base.Update, f.Base.UpdateTip, f.Base.Asked = after, f.Base.Tip, true
			return f.Base
		}
	}
	b.cfg.Log.Warn("bring a pull request up to date with its base", "ticket", o.ticket.Key, "pr", o.ticket.PR, "err", err)
	return f.Base
}

// lapsedReason says why afm counts its request to bring f's pull request
// up to date as failed.
func lapsedReason(f merge.Facts) string {
	return fmt.Sprintf("GitHub did not merge %s into the pull request within %s of afm asking at %s: its head is still %s, %d commit(s) behind %s",
		f.Base.Ref, updateWait, f.Base.AskedAt.UTC().Format(time.RFC3339), shortSHA(f.Pull.HeadSHA), f.Base.Behind, f.Base.Ref)
}

// EventBaseWatched is afm merging into a repo's base branch, recorded so
// afm keeps watching that base's CI after the merge, whether or not any
// pull request into it is still open. The body is a watchedBase.
const EventBaseWatched = "base_watched"

// watchedBase is a repo's base branch afm merged into.
type watchedBase struct {
	Repo string `json:"repo"`
	Base string `json:"base"`
}

// watchBase records that afm merged into p's base in repo.
func (b *backend) watchBase(ctx context.Context, r store.Run, key, repo string, p github.Pull) {
	if p.BaseRef == "" {
		return
	}
	body, err := json.Marshal(watchedBase{Repo: repo, Base: p.BaseRef})
	if err == nil {
		err = b.event(ctx, r.ID, EventBaseWatched, key, string(body))
	}
	if err != nil {
		b.cfg.Log.Warn("record the base afm merged into", "repo", repo, "base", p.BaseRef, "err", err)
	}
}

// watchedBases are the bases afm merged into in runs, each once, in the
// order first seen.
func (b *backend) watchedBases(ctx context.Context, runs []store.Run) []watchedBase {
	var out []watchedBase
	for _, r := range runs {
		evs, err := b.st.ListKindEvents(ctx, r.ID, EventBaseWatched)
		if err != nil {
			b.cfg.Log.Warn("read the bases afm merged into", "run", r.ID, "err", err)
			continue
		}
		for _, e := range evs {
			var w watchedBase
			if json.Unmarshal([]byte(e.Body), &w) == nil && w.Base != "" && !slices.ContainsFunc(out, w.same) {
				out = append(out, w)
			}
		}
	}
	return out
}

func (w watchedBase) same(o watchedBase) bool {
	return strings.EqualFold(w.Repo, o.Repo) && w.Base == o.Base
}

// redBases are the notices of the bases now red or whose CI was
// cancelled, each with its repo as the subject and why as the text. One
// that cannot be read is left out.
func (b *backend) redBases(ctx context.Context, bases []watchedBase) []api.InboxItem {
	var out []api.InboxItem
	for _, w := range bases {
		prs, err := b.cfg.PRs(w.Repo)
		if err != nil {
			continue
		}
		if it, ok := b.baseNotice(ctx, w.Repo, w.Base, prs); ok {
			out = append(out, it)
		}
	}
	return out
}

// baseItems are the inbox notices of every base afm merged into, in any
// run, that is red now: afm merges nothing into it until it is green
// again. A base whose CI was cancelled is said too, as not red. They lift
// on their own once it is green.
func (b *backend) baseItems(ctx context.Context) []api.InboxItem {
	if b.cfg.PRs == nil {
		return nil
	}
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		b.cfg.Log.Warn("list the runs for the bases afm merged into", "err", err)
		return nil
	}
	return b.redBases(ctx, b.watchedBases(ctx, runs))
}
