// Package merge is `afm merge`: a person asks afm to merge a ticket's pull
// request, and afm re-checks approval, checks and merge order at that moment
// before merging. afm never merges on its own; this runs only on a person's
// command.
package merge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ErrRefused is wrapped when a re-check fails: the pull request is left as
// it is, and the error says what it waits for.
var ErrRefused = errors.New("merge refused")

// ErrAlreadyMerged is wrapped, with ErrRefused, when GitHub reads the pull
// request as merged: before afm asked, or after it read it open and GitHub
// then refused the merge. The caller decides whether the merge was its own
// .
var ErrAlreadyMerged = errors.New("already merged")

// OrderWait is a refusal for merge order: the ticket waits for Producer to
// merge first, Why says why, and Hint how to merge it all the same. It
// wraps ErrRefused, so the inbox names the ticket a pull request waits
// for, as afm merge refuses it.
type OrderWait struct {
	Producer string
	Why      string
	Hint     string
}

func (e *OrderWait) Error() string { return ErrRefused.Error() + ": " + e.Why + e.Hint }

// Unwrap is ErrRefused.
func (e *OrderWait) Unwrap() error { return ErrRefused }

// ErrUnknown is wrapped when afm stopped waiting for GitHub after asking it
// to merge: the pull request may or may not have merged.
var ErrUnknown = errors.New("merge outcome unknown")

// Limit is the longest a merge may take, checks, merge and read-back
// together. A merge under way when afm serve shuts down is given this long
// to finish, so a hung gh call cannot hold the server up for ever.
const Limit = 2 * time.Minute

// GitHub's pull request state lags a merge it has accepted by a moment, so
// afm reads a merged pull request back up to readBackTries times,
// readBackWait apart, before calling it unmerged..
const (
	readBackTries = 10
	readBackWait  = time.Second
)

// Host is the part of GitHub merging needs. *github.Client is one.
type Host interface {
	Pull(ctx context.Context, number int) (github.Pull, error)
	Reviews(ctx context.Context, number int) (github.Approval, error)
	// ReviewDecision is GitHub's review decision, empty where the branch
	// rules require no review.
	ReviewDecision(ctx context.Context, number int) (string, error)
	Checks(ctx context.Context, sha string) (github.Checks, error)
	// BaseChecks is a base commit's CI, counting only runs a push or a
	// merge queue started.
	BaseChecks(ctx context.Context, sha string) (github.Checks, error)
	Merge(ctx context.Context, number int, method, sha, subject string) (string, error)
	// BranchHead is a branch's tip now.
	BranchHead(ctx context.Context, branch string) (string, error)
	// Behind is how many commits of base the commit head lacks.
	Behind(ctx context.Context, base, head string) (int, error)
}

// ErrBehind is wrapped, with ErrRefused, when a pull request's CI ran on a
// head that lacks its base's tip: its base moved since, so green there says
// nothing about what the base brought in.
var ErrBehind = errors.New("its CI has not run on the current base")

// Tickets reads a run's tickets. *store.Store is one.
type Tickets interface {
	GetTicket(ctx context.Context, runID int64, key string) (store.Ticket, error)
}

// Producer is a ticket that must merge before another: it produces a
// surface the other consumes, or (Surface empty) blocks it in the tracker.
// OpenWhenJoined is set instead when the other joined the run while this
// one's pull request was open: it names the other's contract this one
// uses, and this one merges first unless it closed unmerged.
type Producer struct {
	Key            string
	Surface        string
	OpenWhenJoined string
}

// Producers lists what must merge before a ticket.
type Producers func(key string) []Producer

// PlanProducers reads merge order from a run's approved plan: the
// producers whose contract a ticket waits on, by the plan's one rule
// (plan.ContractWaits), then its blockers, then those whose open
// pull request used its contract when it joined the run.
func PlanProducers(p plan.Plan) Producers {
	return func(key string) []Producer {
		e, ok := p.Ticket(key)
		if !ok {
			return nil
		}
		var out []Producer
		for _, w := range p.ContractWaits(key) {
			out = append(out, Producer{Key: w.Producer, Surface: w.Surface})
		}
		for _, b := range e.DependsOn {
			out = append(out, Producer{Key: b})
		}
		return append(out, openWhenJoined(p, e)...)
	}
}

// producesAs reports whether e produces the surface the plan graph names
// want.
func producesAs(p plan.Plan, e plan.Entry, want string) bool {
	return slices.ContainsFunc(e.Produces, func(o string) bool { return p.SurfaceOf(e.Ticket, o) == want })
}

// openWhenJoined are the tickets whose pull request was open when e joined
// the run and that use a contract e writes: e merges after them.
func openWhenJoined(p plan.Plan, e plan.Entry) []Producer {
	var out []Producer
	for _, k := range e.JoinedAfter {
		open, ok := p.Ticket(k)
		if !ok {
			continue
		}
		for _, s := range open.Consumes {
			if want := p.SurfaceOf(open.Ticket, s); producesAs(p, e, want) {
				out = append(out, Producer{Key: k, OpenWhenJoined: want})
				break
			}
		}
	}
	return out
}

// ContractCycle reports whether a and b each use, directly or through
// other tickets, a contract the other writes. A cycle through a blocker is
// not one: a blocker is a wait on code.
func ContractCycle(producers Producers, a, b string) bool {
	return usesContractOf(producers, a, b) && usesContractOf(producers, b, a)
}

// usesContractOf reports whether from reaches to by contracts alone.
func usesContractOf(producers Producers, from, to string) bool {
	return reaches(producers, from, to, false)
}

// mergesAfter reports whether from must merge after to, directly or
// through other tickets, by contracts or blockers.
func mergesAfter(producers Producers, from, to string) bool {
	return reaches(producers, from, to, true)
}

// reaches reports whether from reaches to through producers, blockers
// included when withBlockers says so.
func reaches(producers Producers, from, to string, withBlockers bool) bool {
	seen := map[string]bool{from: true}
	next := []string{from}
	for len(next) > 0 {
		k := next[0]
		next = next[1:]
		for _, p := range producers(k) {
			if (p.Surface == "" && !withBlockers) || seen[p.Key] {
				continue
			}
			if p.Key == to {
				return true
			}
			seen[p.Key] = true
			next = append(next, p.Key)
		}
	}
	return false
}

// Done reports whether a ticket is done in the tracker.
type Done func(ctx context.Context, key string) (bool, error)

// Merger merges on a person's command.
type Merger struct {
	host      Host
	tickets   Tickets
	producers Producers
	done      Done
	limit     time.Duration
	mayLag    bool
	prState   PRState
	joined    Joined
	// tries and wait are how often and how far apart a merge is read back.
	tries int
	wait  time.Duration
}

// Result is a merged pull request. Behind is how many of its base's newest
// commits it lacked when it merged, which only a merger that may lag
// allows. Skipped are the producers its merge order did not wait for
// .
type Result struct {
	PR      int
	Commit  string
	URL     string
	Behind  int
	Skipped []Skip
}

// New returns a merger. done is asked about a producer that is not among
// the run's tickets, such as one merged in an earlier run; nil treats every
// such producer as not done.
func New(host Host, tickets Tickets, producers Producers, done Done) *Merger {
	return &Merger{host: host, tickets: tickets, producers: producers, done: done, limit: Limit, tries: readBackTries, wait: readBackWait}
}

// PRState says where a ticket's pull request stands as read from GitHub,
// such as "#12 open on GitHub", for a producer not built in the merging
// run; "" when it cannot say.
type PRState func(ctx context.Context, key string) string

// WithPRState sets how a refusal names the pull request of a producer not
// built in the run, so every refusal for an unmerged producer says where
// its pull request stands.
func (m *Merger) WithPRState(s PRState) *Merger {
	m.prState = s
	return m
}

// WithLimit sets the longest a merge may take in place of Limit.
func (m *Merger) WithLimit(d time.Duration) *Merger {
	m.limit = d
	return m
}

// WithMayLag lets the merger merge a green pull request behind its base,
// where the run brings branches up to date only on a conflict and the
// base's rules do not require an up-to-date head. One GitHub says
// conflicts or is behind is still refused; one of a contract cycle is not,
// as a clean branch is never brought up to date.
func (m *Merger) WithMayLag(mayLag bool) *Merger {
	m.mayLag = mayLag
	return m
}

// Merge re-checks the ticket's pull request and merges it with method at
// the head commit it checked, so a push after the check makes GitHub refuse.
// It then reads the pull request back. A failed re-check wraps ErrRefused.
func (m *Merger) Merge(ctx context.Context, runID int64, key, method string) (Result, error) {
	return m.MergeAs(ctx, runID, key, method, "")
}

// MergeAs is Merge with subject as the merge commit's title; empty leaves
// GitHub's own.
func (m *Merger) MergeAs(ctx context.Context, runID int64, key, method, subject string) (Result, error) {
	deadline := time.Now().Add(m.limit)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	t, err := m.tickets.GetTicket(ctx, runID, key)
	if err != nil {
		return Result{}, fmt.Errorf("merge %s: %w", key, err)
	}
	if t.PR == 0 {
		return Result{}, fmt.Errorf("merge %s: %w: it has no pull request", key, ErrRefused)
	}
	skipped, err := m.Order(ctx, runID, key)
	if err != nil {
		return Result{}, err
	}
	p, err := m.host.Pull(ctx, t.PR)
	if err != nil {
		return Result{}, fmt.Errorf("merge %s: %w", key, err)
	}
	// One of a contract cycle merges only on its base's tip,
	// unless it may lag its base: a branch that merges cleanly is then
	// never brought up to date, so its tip would never come.
	behind, err := m.checkPull(ctx, key, p, m.mayLag)
	if err != nil {
		return Result{}, err
	}
	// Once the merge is asked for, GitHub may do it whatever happens here,
	// so a caller ending (afm serve shutting down) must not stop afm reading
	// back what GitHub did. The merge's own deadline still holds, so a hung
	// gh call cannot keep the server from stopping.
	ctx, cancel = context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()
	if _, err := m.host.Merge(ctx, p.Number, method, p.HeadSHA, subject); errors.Is(err, github.ErrMergeRefused) {
		return Result{}, m.refusedMerge(ctx, key, p.Number, err)
	} else if err != nil {
		return Result{}, m.failed(ctx, key, p, err)
	}
	back, err := m.readBack(ctx, p.Number)
	if err != nil {
		return Result{}, m.failed(ctx, key, p, fmt.Errorf("read back: %w", err))
	}
	if back.State != github.Merged {
		// GitHub took the merge, so it is not a refusal: whether it merged
		// is unknown until GitHub's state catches up.
		return Result{}, fmt.Errorf("merge %s: %w: GitHub accepted the merge but pull request %d still reads %s after %s; "+
			"GitHub's state may not have caught up, and afm's next poll settles the ticket once it does",
			key, ErrUnknown, p.Number, back.State, time.Duration(m.tries-1)*m.wait)
	}
	return Result{PR: p.Number, Commit: back.MergeCommit, URL: p.URL, Behind: behind, Skipped: skipped}, nil
}

// refusedMerge is GitHub's refusal of a merge. GitHub refuses one that
// merged since afm read it open, such as by another afm merge of it under
// way, so the pull request is read once more: merged now is ErrAlreadyMerged,
// and anything else is GitHub's own reason.
func (m *Merger) refusedMerge(ctx context.Context, key string, n int, err error) error {
	if p, rerr := m.host.Pull(ctx, n); rerr == nil && p.State == github.Merged {
		return fmt.Errorf("merge %s: %w: pull request %d: %w since afm read it open", key, ErrRefused, n, ErrAlreadyMerged)
	}
	return fmt.Errorf("merge %s: %w: %w", key, ErrRefused, err)
}

// readBack reads a pull request GitHub has just merged until it reads
// merged or m.tries reads have been made, and returns the last read.
func (m *Merger) readBack(ctx context.Context, n int) (github.Pull, error) {
	var back github.Pull
	for try := 1; ; try++ {
		var err error
		if back, err = m.host.Pull(ctx, n); err != nil || back.State == github.Merged || try >= m.tries {
			return back, err
		}
		select {
		case <-ctx.Done():
			return back, fmt.Errorf("wait to read pull request %d again: %w", n, ctx.Err())
		case <-time.After(m.wait):
		}
	}
}

// withReadBack sets how often and how far apart a merge is read back.
func (m *Merger) withReadBack(tries int, wait time.Duration) *Merger {
	m.tries, m.wait = tries, wait
	return m
}

// failed wraps an error after the merge was asked for. GitHub's refusals
// are handled before it, so whatever failed here (a gh call timing out, the
// merge's limit passing, a dropped connection) leaves GitHub's answer
// unknown: it wraps ErrUnknown and tells the person where to look.
func (m *Merger) failed(ctx context.Context, key string, p github.Pull, err error) error {
	why := "afm could not confirm the merge"
	if ctx.Err() != nil {
		why = fmt.Sprintf("afm stopped waiting for GitHub after %s", m.limit)
	}
	return fmt.Errorf("merge %s: %w: %s; check pull request #%d (%s) to see whether it merged: %w",
		key, ErrUnknown, why, p.Number, p.URL, err)
}

// CheckOrder refuses a consumer before its producers have merged: nil when
// key may merge as far as its order goes, else an error wrapping
// ErrRefused that names the ticket it waits for. afm merge makes it, and
// the inbox and Home ask it before calling a pull request ready to merge,
// so a ticket they list ready merges with the command they show.
// The run may not have polled since a producer merged, so GitHub is asked
// as well. A producer that must itself merge after key is not waited for:
// neither could ever merge first. That is a producer that also uses key's
// contract, or one the tracker says key blocks, which afm started key ahead
// of. checkBase then refuses key unless its CI passed
// on its base's tip, so it cannot depend on code the other has not merged
// , or it may lag its base.
func (m *Merger) CheckOrder(ctx context.Context, runID int64, key string) error {
	_, err := m.Order(ctx, runID, key)
	return err
}

// Order is CheckOrder that also names the producers key does not wait for
// because it was built without them (builtWithout), so the merge
// line can say whom it skipped and why.
func (m *Merger) Order(ctx context.Context, runID int64, key string) ([]Skip, error) {
	var skipped []Skip
	for _, pr := range m.producers(key) {
		if pr.Surface != "" && mergesAfter(m.producers, pr.Key, key) {
			continue
		}
		gone, state, err := m.producerGone(ctx, runID, pr.Key)
		if err != nil {
			return nil, fmt.Errorf("merge %s: %w", key, err)
		}
		if gone {
			continue
		}
		if why := m.builtWithout(ctx, runID, key, pr); why != "" {
			skipped = append(skipped, Skip{Producer: pr.Key, Surface: pr.Surface, Why: why})
			continue
		}
		state = m.stateOf(ctx, pr.Key, state)
		if pr.OpenWhenJoined != "" {
			if m.closedUnmerged(ctx, runID, pr.Key) {
				continue
			}
			why := fmt.Sprintf("%s had its pull request open when %s joined the run, and uses the %s contract %s writes",
				withState(pr.Key, state), key, pr.OpenWhenJoined, key)
			return nil, fmt.Errorf("merge %s: %w", key, &OrderWait{Producer: pr.Key, Why: why, Hint: "; merge it first" + aheadHint(key)})
		}
		return nil, fmt.Errorf("merge %s: %w", key, &OrderWait{Producer: pr.Key, Why: notMerged(pr, state), Hint: "; merge it first" + aheadHint(key)})
	}
	return skipped, nil
}

// stateOf is read, the state of key's pull request read in the run, or,
// when none was, the caller's read of it (WithPRState).
func (m *Merger) stateOf(ctx context.Context, key, read string) string {
	if read != "" || m.prState == nil {
		return read
	}
	return m.prState(ctx, key)
}

// withState is key with its pull request's state, "DEV-2 (#2 open on
// GitHub)", as the merge line names a ticket it waits on; key alone when
// the state is unknown.
func withState(key, state string) string {
	if state == "" {
		return key
	}
	return key + " (" + state + ")"
}

// notMerged says producer pr has not merged and why key waits on it, with
// its pull request's state as GitHub has it when read.
func notMerged(pr Producer, state string) string {
	why := pr.Key + " blocks it"
	if pr.Surface != "" {
		why = pr.Key + " produces " + pr.Surface
	}
	if state == "" {
		return why + " and has not merged"
	}
	return why + " and has not merged (" + state + ")"
}

// aheadHint is how a person merges key ahead of its merge order all the
// same, as an order refusal ends with it.
func aheadHint(key string) string {
	return fmt.Sprintf(", or merge it ahead of its merge order: afm merge %s --ahead-of-order \"<why>\"", key)
}

// closedUnmerged reports whether key's pull request in the run closed
// without merging, so nothing of it is left to merge first. One that
// cannot be read counts as open.
func (m *Merger) closedUnmerged(ctx context.Context, runID int64, key string) bool {
	t, err := m.tickets.GetTicket(ctx, runID, key)
	if err != nil {
		return false
	}
	if t.State == "closed" {
		return true
	}
	if t.PR == 0 {
		return false
	}
	p, err := m.host.Pull(ctx, t.PR)
	return err == nil && p.State == github.Closed
}

// producerGone reports whether producer key is no longer to merge first:
// it merged, or it was dropped from the run, so it never will and
// nothing waits on it. One that cannot be read counts as not
// dropped. state is where its pull request in the run stands, as read from
// GitHub ("#12 open on GitHub"), "" for one not built in the run.
func (m *Merger) producerGone(ctx context.Context, runID int64, key string) (gone bool, state string, err error) {
	// Dropped first: one dropped with no pull request is not asked about
	// elsewhere, where it was never built.
	if t, err := m.tickets.GetTicket(ctx, runID, key); err == nil && t.State == "dropped" {
		return true, "", nil
	}
	return m.producerMerged(ctx, runID, key)
}

func (m *Merger) producerMerged(ctx context.Context, runID int64, key string) (merged bool, state string, err error) {
	t, err := m.tickets.GetTicket(ctx, runID, key)
	if errors.Is(err, store.ErrNotFound) {
		// Not built in this run: it may have merged before it, which only
		// the tracker knows, or the caller's done, which may read further.
		return m.doneElsewhere(ctx, key, "")
	}
	if err != nil {
		return false, "", err //nolint:wrapcheck // the caller names the ticket
	}
	if t.State == "done" {
		return true, "", nil
	}
	if t.PR == 0 {
		// No pull request in this run, as one resumed here after another
		// run built it: that run's may have merged.
		return m.doneElsewhere(ctx, key, "no pull request yet")
	}
	p, err := m.host.Pull(ctx, t.PR)
	if err != nil {
		return false, "", err //nolint:wrapcheck // as above
	}
	return p.State == github.Merged, fmt.Sprintf("#%d %s on GitHub", t.PR, strings.ToLower(string(p.State))), nil
}

// doneElsewhere asks the caller's done about producer key, which has no
// pull request in the run; state is what the run says of it, which the
// caller's read (WithPRState) replaces when it is not merged. A nil done
// takes it as not done.
func (m *Merger) doneElsewhere(ctx context.Context, key, state string) (merged bool, _ string, err error) {
	if m.done == nil {
		return false, state, nil
	}
	if merged, err = m.done(ctx, key); err != nil || merged {
		return merged, "", err
	}
	if m.prState != nil {
		if read := m.prState(ctx, key); read != "" {
			state = read
		}
	}
	return false, state, nil
}

// checkPull refuses unless the pull request is open, approved where GitHub
// requires a review, and green on its head commit, then checks its base
// (checkBase), returning how far behind it the pull request is.
func (m *Merger) checkPull(ctx context.Context, key string, p github.Pull, mayLag bool) (int, error) {
	ch, err := m.checkHead(ctx, key, p)
	if err != nil {
		return 0, err
	}
	behind, err := m.checkBase(ctx, key, p, ch, mayLag)
	if err != nil {
		return 0, err
	}
	// GitHub would refuse it as "not mergeable"; the conflict is the reason
	// a person needs.
	if p.MergeState == "dirty" {
		return 0, fmt.Errorf("merge %s: %w: pull request %d: %s", key, ErrRefused, p.Number, mergeStateWait(p.MergeState, false))
	}
	return behind, nil
}

// checkHead is checkPull's checks of the pull request itself, returning
// its head's checks.
func (m *Merger) checkHead(ctx context.Context, key string, p github.Pull) (github.Checks, error) {
	refuse := func(why string, args ...any) (github.Checks, error) {
		return github.Checks{}, fmt.Errorf("merge %s: %w: pull request %d: %s", key, ErrRefused, p.Number, fmt.Sprintf(why, args...))
	}
	switch p.State {
	case github.Merged:
		return github.Checks{}, fmt.Errorf("merge %s: %w: pull request %d: %w", key, ErrRefused, p.Number, ErrAlreadyMerged)
	case github.Closed:
		return refuse("closed without merging")
	}
	// GitHub refuses to merge a draft (HTTP 405), and p is read just before
	// the merge, so a draft is refused here rather than by GitHub.
	if p.Draft {
		return refuse(DraftWait)
	}
	a, err := m.host.Reviews(ctx, p.Number)
	if err != nil {
		return github.Checks{}, fmt.Errorf("merge %s: %w", key, err)
	}
	d, err := m.host.ReviewDecision(ctx, p.Number)
	if err != nil {
		return github.Checks{}, fmt.Errorf("merge %s: %w", key, err)
	}
	switch reviewDecision(d, a) {
	case ChangesRequested:
		if len(a.ChangesRequested) == 0 {
			return refuse("changes requested on GitHub")
		}
		return refuse("changes requested by %s", strings.Join(a.ChangesRequested, ", "))
	case ReviewRequired:
		if a.Approved() {
			return refuse(moreReviews)
		}
		return refuse("not approved")
	}
	ch, err := m.host.Checks(ctx, p.HeadSHA)
	if err != nil {
		return github.Checks{}, fmt.Errorf("merge %s: %w", key, err)
	}
	switch {
	case ch.Total == 0:
		return refuse("no checks have run on %s", p.HeadSHA)
	case ch.Pending > 0:
		return refuse("%d of %d checks still running", ch.Pending, ch.Total)
	case !ch.Passed():
		return refuse("checks failed: %s", strings.Join(ch.Failing, ", "))
	}
	return ch, nil
}

// checkBase refuses a pull request whose base is red, unless its green CI
// ran on the red tip, or whose green CI ran on a head without its
// base's tip, unless it may lag its base (MayLagFor). It returns how far
// behind the base the pull request is. GitHub always says a pull request's
// base; one with none (only a test's) has nothing to compare.
func (m *Merger) checkBase(ctx context.Context, key string, p github.Pull, checks github.Checks, mayLag bool) (int, error) {
	if p.BaseRef == "" {
		return 0, nil
	}
	b, err := ReadBase(ctx, m.host, p)
	if err != nil {
		return 0, fmt.Errorf("merge %s: %w", key, err)
	}
	if red := b.Red(); red != "" && !b.fixedBy(checks) {
		return 0, fmt.Errorf("merge %s: %w: %s", key, ErrRefused, red)
	}
	b.MayLag = mayLag && MayLagFor(p)
	if w := b.behindWait(); w != "" {
		return 0, fmt.Errorf("merge %s: %w: %w: pull request %d: %s", key, ErrRefused, ErrBehind, p.Number, strings.TrimPrefix(w, "CI on the new base: "))
	}
	return b.Behind, nil
}

// MayLagFor is whether GitHub's mergeable state lets pull request p merge
// behind its base: not in conflict with it, and not behind it, which
// GitHub says only where the base's rules require an up-to-date head.
func MayLagFor(p github.Pull) bool {
	return p.MergeState != "dirty" && p.MergeState != "behind"
}

// BaseReader is the part of GitHub reading a pull request's base needs.
type BaseReader interface {
	BranchHead(ctx context.Context, branch string) (string, error)
	Behind(ctx context.Context, base, head string) (int, error)
	BaseChecks(ctx context.Context, sha string) (github.Checks, error)
}

// ReadBase reads where a pull request's base stands now: its tip, how many
// of the tip's commits the pull request's head lacks, and the tip's CI as
// a push or merge queue ran it: a person's manual run of a deploy does not
// make the base red.
func ReadBase(ctx context.Context, gh BaseReader, p github.Pull) (Base, error) {
	b := Base{Ref: p.BaseRef}
	var err error
	if b.Tip, err = gh.BranchHead(ctx, p.BaseRef); err != nil {
		return Base{}, fmt.Errorf("read base %s: %w", p.BaseRef, err)
	}
	if b.Behind, err = gh.Behind(ctx, b.Tip, p.HeadSHA); err != nil {
		return Base{}, fmt.Errorf("compare pull request %d with %s: %w", p.Number, p.BaseRef, err)
	}
	if b.Checks, err = gh.BaseChecks(ctx, b.Tip); err != nil {
		return Base{}, fmt.Errorf("read %s's CI: %w", p.BaseRef, err)
	}
	return b, nil
}
