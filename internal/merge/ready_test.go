package merge

import (
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// readyFacts are a pull request GitHub may merge: open, clean, approved
// and green, with no must-fix finding.
func readyFacts() Facts {
	return Facts{
		Pull:     github.Pull{Number: 7, State: github.Open, HeadSHA: "h7", MergeState: "clean"},
		Approval: approvedBy("ann"),
		Checks:   github.Checks{Total: 3},
		CI:       "passed",
		Live:     true,
	}
}

func TestAssessOffersOnlyMergeableGreenPullRequests(t *testing.T) {
	tests := []struct {
		name  string
		set   func(*Facts)
		waits []string
		doing string
	}{
		{name: "ready", set: func(*Facts) {}},
		{name: "unstable is GitHub's mergeable with a check not required", set: func(f *Facts) { f.Pull.MergeState = "unstable" }},
		{name: "a conflict", set: func(f *Facts) { f.Pull.MergeState = "dirty" },
			waits: []string{"conflicts with its base"}, doing: "base merge: afm merges the base in and resolves the conflicts"},
		{name: "behind its base", set: func(f *Facts) { f.Pull.MergeState = "behind" },
			waits: []string{"behind its base"}, doing: "base merge: afm merges the base in"},
		{name: "behind with no run to merge the base", set: func(f *Facts) { f.Pull.MergeState, f.Live = "behind", false },
			waits: []string{"behind its base"}, doing: "nothing: no run of afm is building it; resume the ticket"},
		{name: "red CI under a fix round", set: func(f *Facts) {
			f.Checks, f.CI, f.CIRounds, f.Pull.MergeState = github.Checks{Total: 3, Failing: []string{"test"}}, "fixing", 2, "unstable"
		}, waits: []string{"CI failed: test"}, doing: "fix round 2: the builder fixes the failing checks"},
		{name: "CI still running", set: func(f *Facts) { f.Checks, f.CI = github.Checks{Total: 3, Pending: 1}, "pending" },
			waits: []string{"CI running (1 of 3 checks)"}},
		{name: "no CI yet", set: func(f *Facts) { f.Checks = github.Checks{} }, waits: []string{"no CI has run"}},
		{name: "CI stalled", set: func(f *Facts) {
			f.Checks, f.CI = github.Checks{Total: 3, Failing: []string{"lint"}}, "stalled"
		}, waits: []string{"CI failed: lint"}, doing: "nothing: CI still failed after afm's fix rounds; it waits for you"},
		{name: "CI held for infrastructure failures", set: func(f *Facts) {
			f.Checks, f.CI = github.Checks{Total: 3, Failing: []string{"PR Conventions"}}, "held"
		}, waits: []string{"CI failed: PR Conventions"},
			doing: "nothing: CI keeps failing for infrastructure reasons after afm's reruns; it waits for your decision to re-run or wait"},
		{name: "CI held as the repo reports no checks", set: func(f *Facts) { f.Checks, f.CI = github.Checks{}, "none" },
			waits: []string{"no CI has run"}, doing: "nothing: the repo reports no checks and does not allow that; it waits for you to merge it or add CI"},
		{name: "review changes requested", set: func(f *Facts) { f.Approval = github.Approval{ChangesRequested: []string{"bob"}} },
			waits: []string{"changes requested by bob"}},
		{name: "not approved where review is required", set: func(f *Facts) {
			f.Approval, f.Decision, f.Pull.MergeState = github.Approval{}, ReviewRequired, "blocked"
		}, waits: []string{"approval on GitHub"}},
		// A repo whose rules require no review gives no review decision:
		// afm does not wait for an approval GitHub would not.
		{name: "no approval on a repo that requires none", set: func(f *Facts) { f.Approval = github.Approval{} }},
		{name: "approved once, rules want another review", set: func(f *Facts) { f.Decision, f.Pull.MergeState = ReviewRequired, "blocked" },
			waits: []string{"another approval on GitHub: its branch rules want more reviews"}},
		{name: "GitHub says changes requested", set: func(f *Facts) { f.Decision = ChangesRequested },
			waits: []string{"changes requested on GitHub"}},
		{name: "a must-fix finding", set: func(f *Facts) { f.MustFix = 2 }, waits: []string{"2 must-fix findings"}},
		{name: "blocked by branch rules alone", set: func(f *Facts) { f.Pull.MergeState = "blocked" },
			waits: []string{"GitHub's branch rules block it"}},
		{name: "GitHub still working it out", set: func(f *Facts) { f.Pull.MergeState = "unknown" },
			waits: []string{"GitHub is still checking whether it merges cleanly"}},
		{name: "a draft", set: func(f *Facts) { f.Pull.MergeState = "draft" }, waits: []string{"a draft"}},
		{name: "already merged", set: func(f *Facts) { f.Pull.State = github.Merged }, waits: []string{"already merged"}},
		// Green on an older base is not green: the base may have brought in
		// what breaks it.
		{name: "green only on an older base", set: func(f *Facts) { f.Base = Base{Ref: "main", Tip: "t2", Behind: 1} },
			waits: []string{"CI on the new base: its CI ran before main moved on by 1 commit"},
			doing: "nothing yet: afm has not started updating its branch to main's newest commits"},
		// Where afm updates branches only on a conflict and the base's rules
		// do not require an up-to-date head, green behind it counts.
		{name: "green on an older base it may lag", set: func(f *Facts) { f.Base = Base{Ref: "main", Tip: "t2", Behind: 3, MayLag: true} }},
		{name: "afm asked GitHub to merge the new base in", set: func(f *Facts) {
			f.Base = Base{Ref: "main", Tip: "t2", Behind: 2, Update: "DEV-28 #8 merged as m8", Asked: true}
		}, waits: []string{"CI on the new base: its CI ran before main moved on by 2 commits"},
			doing: "updating its branch to main's newest commits: afm asked GitHub to merge main into it since DEV-28 #8 merged as m8; CI runs again on the new head"},
		{name: "CI running on the new base", set: func(f *Facts) {
			f.Base = Base{Ref: "main", Tip: "t2", Update: "DEV-28 #8 merged as m8"}
			f.Checks = github.Checks{Total: 3, Pending: 1}
		}, waits: []string{"CI running (1 of 3 checks) on the new base: main since DEV-28 #8 merged as m8"}},
		{name: "green on the new base", set: func(f *Facts) { f.Base = Base{Ref: "main", Tip: "t2", Update: "DEV-28 #8 merged as m8"} }},
		// Green on a head holding the red tip cannot make main worse, and
		// may fix it.
		{name: "green on the red base's tip", set: func(f *Facts) {
			f.Base = Base{Ref: "main", Tip: "00a33b1f9", Checks: github.Checks{Total: 4, Failing: []string{"test"}}, RedAfter: "after afm merged DEV-28 #8 as m8"}
		}},
		{name: "red on the red base's tip", set: func(f *Facts) {
			f.Base = Base{Ref: "main", Tip: "00a33b1f9", Checks: github.Checks{Total: 4, Failing: []string{"test"}}, RedAfter: "after afm merged DEV-28 #8 as m8"}
			f.Checks, f.Pull.MergeState = github.Checks{Total: 3, Failing: []string{"test"}}, "unstable"
		}, waits: []string{
			"CI failed: test",
			"main is red: CI failed on 00a33b1 (test) after afm merged DEV-28 #8 as m8; until it is green, afm merges into main only a pull request whose CI passed on its red tip",
		}},
		{name: "behind a red base", set: func(f *Facts) {
			f.Base = Base{Ref: "main", Tip: "t2", Behind: 1, Checks: github.Checks{Total: 1, Failing: []string{"test"}}}
		}, waits: []string{
			"CI on the new base: its CI ran before main moved on by 1 commit",
			"main is red: CI failed on t2 (test); until it is green, afm merges into main only a pull request whose CI passed on its red tip",
		}, doing: "nothing: afm updates its branch once main is green again"},
		{name: "the base's CI still running", set: func(f *Facts) {
			f.Base = Base{Ref: "main", Tip: "t2", Checks: github.Checks{Total: 4, Pending: 2, Failing: []string{"lint"}}}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := readyFacts()
			tt.set(&f)
			got := Assess(f)
			if got.Ready != (len(tt.waits) == 0) || !slices.Equal(got.Waits, tt.waits) || got.Doing != tt.doing {
				t.Errorf("Assess = %+v, want ready %v, waits %q, doing %q", got, len(tt.waits) == 0, tt.waits, tt.doing)
			}
		})
	}
}

// A draft is never ready to merge, whatever GitHub's mergeable state says,
// as GitHub refuses to merge one. A draft whose only wait is being a draft
// is one afm marks ready for review when asked to merge it.
func TestADraftIsNeverReady(t *testing.T) {
	tests := []struct {
		name       string
		set        func(*Facts)
		waits      []string
		marksReady bool
	}{
		{name: "green and clean but a draft", set: func(f *Facts) { f.Pull.Draft = true },
			waits: []string{DraftWait}, marksReady: true},
		{name: "a draft GitHub calls a draft", set: func(f *Facts) { f.Pull.Draft, f.Pull.MergeState = true, "draft" },
			waits: []string{DraftWait}, marksReady: true},
		{name: "a draft with no approval on a repo that requires none", set: func(f *Facts) {
			f.Pull.Draft, f.Approval = true, github.Approval{}
		}, waits: []string{DraftWait}, marksReady: true},
		{name: "a draft whose CI is running", set: func(f *Facts) {
			f.Pull.Draft, f.Checks = true, github.Checks{Total: 3, Pending: 1}
		}, waits: []string{DraftWait, "CI running (1 of 3 checks)"}},
		{name: "a draft with a must-fix", set: func(f *Facts) { f.Pull.Draft, f.MustFix = true, 1 },
			waits: []string{DraftWait, "1 must-fix finding"}},
		{name: "a draft waiting on approval", set: func(f *Facts) {
			f.Pull.Draft, f.Approval, f.Decision, f.Pull.MergeState = true, github.Approval{}, ReviewRequired, "draft"
		}, waits: []string{DraftWait, "approval on GitHub"}},
		{name: "a draft behind its base", set: func(f *Facts) { f.Pull.Draft, f.Base = true, Base{Ref: "main", Tip: "t2", Behind: 1} },
			waits: []string{DraftWait, "CI on the new base: its CI ran before main moved on by 1 commit"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := readyFacts()
			tt.set(&f)
			got := Assess(f)
			if got.Ready || !slices.Equal(got.Waits, tt.waits) || got.MarksReady != tt.marksReady {
				t.Errorf("Assess = %+v, want not ready, waits %q, marks ready %v", got, tt.waits, tt.marksReady)
			}
		})
	}
}

// afm asks GitHub to bring a pull request up to date once per base commit,
// whoever moved the base, and never with a red base.
func TestBaseStaleOncePerBaseCommit(t *testing.T) {
	red := github.Checks{Total: 1, Failing: []string{"test"}}
	tests := []struct {
		name string
		base Base
		want bool
	}{
		{name: "up to date", base: Base{Ref: "main", Tip: "t2"}},
		{name: "behind, never asked", base: Base{Ref: "main", Tip: "t2", Behind: 1}, want: true},
		{name: "behind, asked for this tip", base: Base{Ref: "main", Tip: "t2", Behind: 1, UpdateTip: "t2"}},
		{name: "behind, asked for an older tip", base: Base{Ref: "main", Tip: "t3", Behind: 1, UpdateTip: "t2"}, want: true},
		{name: "behind, asked for this tip and lapsed", base: Base{Ref: "main", Tip: "t2", Behind: 1, UpdateTip: "t2", Lapsed: true}, want: true},
		{name: "behind a red base", base: Base{Ref: "main", Tip: "t2", Behind: 1, Checks: red}},
		{name: "behind a base it may lag", base: Base{Ref: "main", Tip: "t2", Behind: 1, MayLag: true}},
		{name: "base unread", base: Base{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.base.Stale(); got != tt.want {
				t.Errorf("Stale() = %v, want %v", got, tt.want)
			}
		})
	}
}

// A pull request is blocked on review when GitHub wants a review and afm's
// builder has nothing to do about it; while a fix round or base merge is
// under way, the builder acts first.
func TestAssessSaysWhenOnlyAReviewHoldsAPullRequest(t *testing.T) {
	tests := []struct {
		name string
		set  func(*Facts)
		want string
	}{
		{name: "approved", set: func(*Facts) {}},
		{name: "no review yet", set: func(f *Facts) { f.Approval, f.Decision = github.Approval{}, ReviewRequired }, want: ReviewRequired},
		{name: "no review on a repo that requires none", set: func(f *Facts) { f.Approval = github.Approval{} }},
		{name: "changes requested", set: func(f *Facts) {
			f.Approval = github.Approval{Approvers: []string{"ann"}, ChangesRequested: []string{"bob"}}
		},
			want: ChangesRequested},
		{name: "no review and red CI afm gave up on", set: func(f *Facts) {
			f.Approval, f.Decision = github.Approval{}, ReviewRequired
			f.Checks, f.CI = github.Checks{Total: 3, Failing: []string{"lint"}}, "stalled"
		}, want: ReviewRequired},
		{name: "no review while the builder fixes CI", set: func(f *Facts) {
			f.Approval, f.Checks, f.CI, f.CIRounds = github.Approval{}, github.Checks{Total: 3, Failing: []string{"lint"}}, "fixing", 1
		}},
		{name: "no review while afm merges the base in", set: func(f *Facts) { f.Approval, f.Pull.MergeState = github.Approval{}, "behind" }},
		{name: "closed", set: func(f *Facts) { f.Approval, f.Pull.State = github.Approval{}, github.Closed }},
		// GitHub's decision rules: one approval does not unblock a pull
		// request whose branch rules want a second, or a code owner's.
		{name: "approved once, rules want more", set: func(f *Facts) { f.Decision, f.Pull.MergeState = ReviewRequired, "blocked" },
			want: ReviewRequired},
		{name: "GitHub says changes requested", set: func(f *Facts) { f.Decision = ChangesRequested }, want: ChangesRequested},
		{name: "GitHub approved", set: func(f *Facts) { f.Decision = "APPROVED" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := readyFacts()
			tt.set(&f)
			if got := Assess(f).Review; got != tt.want {
				t.Errorf("Assess(...).Review = %q, want %q", got, tt.want)
			}
		})
	}
}

// Unsettled is what holds a pull request before a person is asked to
// approve it: CI not passed on its head, or a must-fix from afm's QA or
// review. A review alone, or GitHub's merge state, is not.
func TestAssessSaysWhatCIAndAfmStillHoldAPullRequestOn(t *testing.T) {
	tests := []struct {
		name string
		set  func(*Facts)
		want []string
	}{
		{name: "green and clean", set: func(*Facts) {}},
		{name: "green, waiting on review", set: func(f *Facts) { f.Approval, f.Pull.MergeState = github.Approval{}, "blocked" }},
		{name: "behind its base", set: func(f *Facts) { f.Pull.MergeState = "behind" }},
		{name: "no checks yet", set: func(f *Facts) { f.Checks = github.Checks{} }, want: []string{"no CI has run"}},
		{name: "CI running", set: func(f *Facts) { f.Approval, f.Checks = github.Approval{}, github.Checks{Total: 24, Pending: 1} },
			want: []string{"CI running (1 of 24 checks)"}},
		{name: "CI failed", set: func(f *Facts) { f.Checks = github.Checks{Total: 24, Failing: []string{"utils"}} },
			want: []string{"CI failed: utils"}},
		{name: "a must-fix", set: func(f *Facts) { f.MustFix = 2 }, want: []string{"2 must-fix findings"}},
		{name: "green only on an older base", set: func(f *Facts) { f.Base = Base{Ref: "main", Behind: 3} },
			want: []string{"CI on the new base: its CI ran before main moved on by 3 commits"}},
		{name: "a red base is not the pull request's to settle", set: func(f *Facts) {
			f.Base = Base{Ref: "main", Tip: "t2", Checks: github.Checks{Total: 1, Failing: []string{"test"}}}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := readyFacts()
			tt.set(&f)
			if got := Assess(f).Unsettled; !slices.Equal(got, tt.want) {
				t.Errorf("Assess(...).Unsettled = %q, want %q", got, tt.want)
			}
		})
	}
}
