package merge

import (
	"fmt"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// Base is where a pull request's base branch stands as read just now: Ref
// is the branch, Tip its commit, Behind how many of the tip's commits the
// pull request's head lacks, and Checks the tip's own CI. A pull request's
// green CI counts only when Behind is zero: CI on an older base does not
// say what the newer one brought in does to it.
//
// RedAfter names the afm merge that turned a red base red, as a clause
// ("after afm merged DEV-28 #8 as m8"), empty when none is known. Update is
// why afm last asked GitHub to merge the base into this pull request
// ("DEV-28 #8 merged as m8", "main moved on to t2"), and UpdateTip the base
// commit it asked for, so it asks once per base commit; Asked says that
// request is still at the head it was made for, so GitHub's merge has not
// landed yet. Lapsed says GitHub took too long over that request: it may
// accept one and never act on it, so afm logs it as failed and asks again
// rather than waiting for ever; AskedAt is when afm asked.
//
// MayLag says the pull request may merge behind its base: its run brings
// branches up to date only on a conflict, it merges cleanly and the base's
// rules do not require an up-to-date head. Its green CI then counts behind
// the base, and afm asks for no update.
type Base struct {
	Ref       string
	Tip       string
	Behind    int
	Checks    github.Checks
	RedAfter  string
	Update    string
	UpdateTip string
	Asked     bool
	Lapsed    bool
	AskedAt   time.Time
	MayLag    bool
}

// Stale says afm should ask GitHub to merge the base into an open pull
// request: its CI ran on an older base, the base is not red (merging a red
// base in only spreads the failure), and afm has not yet asked for this
// base commit. Whoever moved the base, the pull request is brought up to
// date, unless it may lag it. A request that lapsed is made
// again.
func (b Base) Stale() bool {
	return b.behind() && b.Red() == "" && b.Tip != "" && (b.UpdateTip != b.Tip || b.Lapsed)
}

// behind is whether the pull request's CI ran on an older base it may not
// lag.
func (b Base) behind() bool { return b.Behind > 0 && !b.MayLag }

// Red is what a failed CI on the base's tip says, or "" while it is green,
// running or unread. afm merges nothing into a red base: every pull request
// merged after it would inherit the failure. The one exception is a pull
// request whose CI passed on the red tip itself. A check whose
// run was cancelled does not make it red: nothing ran to fail.
func (b Base) Red() string {
	failed := b.Checks.Failed()
	if !b.Checks.Completed() || len(failed) == 0 {
		return ""
	}
	s := fmt.Sprintf("%s is red: CI failed on %s (%s)", b.Ref, short(b.Tip), strings.Join(failed, ", "))
	if b.RedAfter != "" {
		s += " " + b.RedAfter
	}
	return s + fmt.Sprintf("; until it is green, afm merges into %s only a pull request whose CI passed on its red tip", b.Ref)
}

// Cancelled is what a base's tip says whose CI finished with no check
// failed but some cancelled, "" otherwise. afm merges into it as into a
// green base and blames no merge for it: a person cancelled the run, or
// it hung, so it says nothing about the code.
func (b Base) Cancelled() string {
	if !b.Checks.Completed() || len(b.Checks.Cancelled) == 0 || len(b.Checks.Failed()) > 0 {
		return ""
	}
	return fmt.Sprintf("%s's CI was cancelled on %s (%s), so afm does not call it red and merges into it as on a green base",
		b.Ref, short(b.Tip), strings.Join(b.Checks.Cancelled, ", "))
}

// fixedBy says a pull request whose head CI is checks, and which holds the
// base's tip, fixes the red base: its CI passed where the base's fails.
func (b Base) fixedBy(checks github.Checks) bool {
	return b.Red() != "" && b.Tip != "" && b.Behind == 0 && checks.Passed()
}

// behindWait is what a pull request whose CI ran on an older base waits on.
func (b Base) behindWait() string {
	if !b.behind() {
		return ""
	}
	return fmt.Sprintf("CI on the new base: its CI ran before %s moved on by %d commit%s", b.Ref, b.Behind, plural(b.Behind))
}

// behindDoing is what afm is doing about a pull request behind its base:
// waiting for the merge it asked GitHub for, or nothing yet. It says
// updating only once afm has asked for this pull request's head: it once said
// so for 20 minutes while nothing tracked the ticket.
func (b Base) behindDoing() string {
	s := fmt.Sprintf("%s %s's newest commits: ", updatingBranch, b.Ref)
	switch {
	case !b.Asked && b.Red() != "":
		return fmt.Sprintf("nothing: afm updates its branch once %s is green again", b.Ref)
	case b.Lapsed:
		return fmt.Sprintf("asking again: GitHub has not merged %s into it since afm asked at %s, so afm logged that update as failed",
			b.Ref, b.AskedAt.UTC().Format("15:04 MST"))
	case b.Asked:
		return s + fmt.Sprintf("afm asked GitHub to merge %s into it since %s; CI runs again on the new head", b.Ref, b.Update)
	}
	return fmt.Sprintf("nothing yet: afm has not started %s %s's newest commits", updatingBranch, b.Ref)
}

// updatingBranch begins what afm is doing about a pull request behind its
// base.
const updatingBranch = "updating its branch to"

// ciSuffix marks the CI wait of a pull request afm brought up to date as
// CI on the new base, so a person sees why it runs again.
func (b Base) ciSuffix() string {
	if b.Update == "" || b.Behind > 0 || b.Asked {
		return ""
	}
	return fmt.Sprintf(" on the new base: %s since %s", b.Ref, b.Update)
}

// short is a commit as people read it.
func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
