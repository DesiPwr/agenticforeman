package merge

import (
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// Facts are what decides whether a pull request is ready to merge: the
// pull request, its reviews and checks as GitHub has them now, the must-fix
// findings left by afm's QA and review, where afm's CI gate has it (CI and
// CIRounds, as scheduler.CIState reports them) and whether a run of afm is
// still building it, so acts on it. Decision is GitHub's review decision
// (ReviewRequired, ChangesRequested, APPROVED), empty when unread or when
// the branch rules require no review. Base is where its base branch
// stands, zero when unread.
type Facts struct {
	Pull     github.Pull
	Approval github.Approval
	Decision string
	Checks   github.Checks
	MustFix  int
	CI       string
	CIRounds int
	Live     bool
	Base     Base
}

// The review decisions that block a pull request, as GitHub names them.
const (
	ReviewRequired   = "REVIEW_REQUIRED"
	ChangesRequested = "CHANGES_REQUESTED"
)

// Readiness is whether a pull request is ready to merge, and if not what
// it waits on and what afm is doing about it (empty when nothing). Review
// is set when it is blocked on review with nothing for afm's builder to do:
// ReviewRequired or ChangesRequested. Unsettled are the waits on CI and on
// afm's own QA and review: CI not passed on its head, or a must-fix. Until
// they clear, no person is asked to approve it. Updating says afm is
// bringing its branch up to its base's newest commits. FixesRed says it
// fixes its red base, as Facts.FixesRed.
type Readiness struct {
	Ready     bool
	Waits     []string
	Doing     string
	Review    string
	Unsettled []string
	Updating  bool
	FixesRed  bool
	// MarksReady says it is a draft whose only wait is being a draft: afm
	// marks it ready for review when a person asks to merge it, then merges.
	MarksReady bool
}

// DraftWait is the wait of a draft: GitHub refuses to merge one.
const DraftWait = "still a draft: waits for afm to mark it ready (CI and review on its current head)"

// FixesRed says the pull request's CI passed on a head that holds its red
// base's tip: it cannot make the base worse, and may fix it, so it may
// merge while every other pull request into that base is held.
func (f Facts) FixesRed() bool {
	return f.Base.fixedBy(f.Checks)
}

// Assess says whether a pull request is ready to merge: open, approved
// where GitHub requires a review, no changes requested, every check passed on a head that holds its
// base's tip, its base not red unless it fixes it, no must-fix finding and GitHub saying it
// may merge. These are the checks a merge makes again at
// the moment it runs, so only what would merge is offered.
func Assess(f Facts) Readiness {
	switch f.Pull.State {
	case github.Merged:
		return Readiness{Waits: []string{"already merged"}}
	case github.Closed:
		return Readiness{Waits: []string{"closed without merging"}}
	}
	var waits, unsettled []string
	if w := reviewWait(f); w != "" {
		waits = append(waits, w)
	}
	if w := checksWait(f.Checks); w != "" {
		unsettled = append(unsettled, w+f.Base.ciSuffix())
	}
	if w := f.Base.behindWait(); w != "" {
		unsettled = append(unsettled, w)
	}
	if f.MustFix > 0 {
		unsettled = append(unsettled, fmt.Sprintf("%d must-fix finding%s", f.MustFix, plural(f.MustFix)))
	}
	waits = append(waits, unsettled...)
	// GitHub's mergeable state need not say draft for a draft, so the pull
	// request's own draft flag decides, and the draft is said once.
	if w := mergeStateWait(f.Pull.MergeState, len(waits) > 0); w != "" && (!f.Pull.Draft || f.Pull.MergeState != "draft") {
		waits = append(waits, w)
	}
	// A red base holds every pull request into it but one green on its red
	// tip, so it is not this one's to settle before a person is asked to
	// approve it.
	fixes := f.FixesRed()
	if w := f.Base.Red(); w != "" && !fixes {
		waits = append(waits, w)
	}
	marks := false
	if f.Pull.Draft {
		marks = len(waits) == 0
		waits = slices.Insert(waits, 0, DraftWait)
	}
	r := Readiness{Ready: len(waits) == 0, Waits: waits, Doing: doing(f), Unsettled: unsettled, FixesRed: fixes, MarksReady: marks}
	r.Updating = strings.HasPrefix(r.Doing, updatingBranch)
	if d := f.decision(); d != "" && (r.Doing == "" || strings.HasPrefix(r.Doing, "nothing")) {
		r.Review = d
	}
	return r
}

// decision is the review decision holding a pull request: GitHub's own,
// which knows when its branch rules want a review, a second approval or a
// code owner's, or a reviewer's request for changes. GitHub gives no
// decision where its rules require no review, so a pull request there
// waits for no approval.
func (f Facts) decision() string {
	return reviewDecision(f.Decision, f.Approval)
}

// reviewDecision is decision for GitHub's review decision d and reviews a.
func reviewDecision(d string, a github.Approval) string {
	switch {
	case d == ChangesRequested || len(a.ChangesRequested) > 0:
		return ChangesRequested
	case d == ReviewRequired:
		return ReviewRequired
	}
	return ""
}

// reviewWait is what a pull request waits on from its reviewers, in words.
func reviewWait(f Facts) string {
	switch f.decision() {
	case ChangesRequested:
		if len(f.Approval.ChangesRequested) == 0 {
			return "changes requested on GitHub"
		}
		return "changes requested by " + strings.Join(f.Approval.ChangesRequested, ", ")
	case ReviewRequired:
		if f.Approval.Approved() {
			return moreReviews
		}
		return "approval on GitHub"
	}
	return ""
}

// moreReviews is the wait of an approved pull request whose branch rules
// want more reviews, as a second approval or a code owner's.
const moreReviews = "another approval on GitHub: its branch rules want more reviews"

func checksWait(c github.Checks) string {
	switch {
	case c.Total == 0:
		return "no CI has run"
	case c.Pending > 0:
		return fmt.Sprintf("CI running (%d of %d checks)", c.Pending, c.Total)
	case !c.Passed():
		return "CI failed: " + strings.Join(c.Failing, ", ")
	}
	return ""
}

// mergeStateWait is what GitHub's mergeable state says a pull request waits
// on. Blocked is GitHub's branch rules wanting an approval or a check, so
// it is said only when nothing else already explains it.
func mergeStateWait(state string, explained bool) string {
	switch state {
	case "clean", "unstable", "has_hooks":
		return ""
	case "dirty":
		return "conflicts with its base"
	case "behind":
		return "behind its base"
	case "draft":
		return "a draft"
	case "blocked":
		if explained {
			return ""
		}
		return "GitHub's branch rules block it"
	}
	return "GitHub is still checking whether it merges cleanly"
}

// doing is what afm is doing about a pull request that waits: a CI fix
// round or rerun, or merging the base in, which a run does only while it
// is building the ticket.
func doing(f Facts) string {
	switch f.CI {
	case "fixing":
		return fmt.Sprintf("fix round %d: the builder fixes the failing checks", f.CIRounds)
	case "rerunning":
		return "rerunning the failed checks"
	case "held":
		return "nothing: CI keeps failing for infrastructure reasons after afm's reruns; it waits for your decision to re-run or wait"
	case "retitled":
		return "a check refused the pull request's title; afm retitled it to its shape and runs the check again"
	case "stalled":
		return "nothing: CI still failed after afm's fix rounds; it waits for you"
	case "none":
		return "nothing: the repo reports no checks and does not allow that; it waits for you to merge it or add CI"
	}
	base := ""
	switch {
	case f.Pull.MergeState == "dirty":
		base = "base merge: afm merges the base in and resolves the conflicts"
	case f.Pull.MergeState == "behind":
		base = "base merge: afm merges the base in"
	case f.Base.behind():
		return f.Base.behindDoing()
	default:
		return ""
	}
	if !f.Live {
		return "nothing: no run of afm is building it; resume the ticket"
	}
	return base
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
