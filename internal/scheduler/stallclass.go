package scheduler

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// What a stall's evidence says needs fixing: setup, the
// environment, CI configuration, the pack, permissions or a base
// conflict, which no builder fixes and which afm retries once fixed; or
// code, the criteria, tests or review findings. Most stalls seen in early
// runs were setup and reached the person looking like code.
const (
	StallSetup = "setup"
	StallCode  = "code"
)

// Who owns a stall's fix.
const (
	ownerOperator = "the operator"
	ownerCI       = "the repo's CI owner"
	ownerPack     = "the pack's maintainer"
	ownerBuilder  = "the builder"
	ownerPerson   = "the run's owner"
)

// StallLabel is a stall's class, its cause in a few words, what to fix
// and who owns the fix.
type StallLabel struct {
	Class string `json:"class"`
	Cause string `json:"cause"`
	Fix   string `json:"fix"`
	Owner string `json:"owner"`
}

// setupSign is evidence in a stall's reason of a setup cause, any of its
// words, in lower case.
type setupSign struct {
	words []string
	label StallLabel
}

// setupSigns are read in order; the first that matches labels the stall.
var setupSigns = []setupSign{
	{[]string{"sonar"}, StallLabel{StallSetup, "the Sonar check", "fix the repo's Sonar project or quality gate settings, or its token in CI", ownerCI}},
	{[]string{"permission denied", "operation not permitted", "eacces", "access denied"},
		StallLabel{StallSetup, "permissions on the build host", "give afm's user access to the path named in the stall", ownerOperator}},
	{[]string{"migrations gate", "migration gate", "migrations check"},
		StallLabel{StallSetup, "the CI migrations gate", "fix the migrations gate's configuration in the repo's CI", ownerCI}},
	{[]string{"merge conflict", "conflict with the base", "conflicts with the base", "base conflict"},
		StallLabel{StallSetup, "a conflict with the base branch", "resolve the conflict with the base branch on the pull request", ownerOperator}},
	{[]string{".github/workflows", "workflow file", "ci configuration", "secret is not set", "missing secret"},
		StallLabel{StallSetup, "the repo's CI configuration", "fix the CI workflow or its secrets", ownerCI}},
	{[]string{"pack's", "the pack ", "recipe", "prepare:"},
		StallLabel{StallSetup, "the pack's setup", "fix the pack's stack, recipe or prepare step for this repo", ownerPack}},
}

// kindLabels label the hold kinds afm's own infrastructure causes.
var kindLabels = map[string]StallLabel{
	HoldWorktree:    {StallSetup, "the worktree", "check the clone, its remote and the disk afm builds on", ownerOperator},
	HoldStack:       {StallSetup, "the pack's test stack", "fix the pack's stack so it comes up for this repo", ownerPack},
	HoldDocker:      {StallSetup, "Docker", "start Docker's daemon on the build host", ownerOperator},
	HoldInterrupted: {StallSetup, "the builder's runtime", "check the Claude CLI login, usage and the build host", ownerOperator},
}

// ClassifyStall labels a stall from its hold kind and reason. Evidence in
// the reason of a setup cause wins over the kind, as a Sonar failure
// holds a ticket as CI; a person's decision, review findings, failing
// tests and a builder's own block are code.
func ClassifyStall(kind, reason string) StallLabel {
	if kind != HoldPerson {
		low := strings.ToLower(reason)
		for _, s := range setupSigns {
			for _, w := range s.words {
				if strings.Contains(low, w) {
					return s.label
				}
			}
		}
	}
	if l, ok := kindLabels[kind]; ok {
		return l
	}
	switch kind {
	case HoldPerson:
		return StallLabel{StallCode, "a decision on the criteria", "answer the decision the ticket waits on", ownerPerson}
	case HoldReview:
		return StallLabel{StallCode, "review findings", "fix the findings, or resume it with a note on them", ownerBuilder}
	case HoldCI:
		return StallLabel{StallCode, "failing checks", "fix the failing tests or checks the stall names", ownerBuilder}
	}
	return StallLabel{StallCode, "the criteria or tests", "fix what the builder reported, or clarify the criteria", ownerBuilder}
}

// labelText is the sentence a held ticket's comment ends with: what kind
// of stall it is, what to fix and who owns it, and for a setup stall that
// afm retries it once fixed.
func labelText(l StallLabel) string {
	switch l.Class {
	case StallSetup:
		return fmt.Sprintf("\n\nThis is a setup stall (%s), not the code: %s; %s owns it. afm builds it again once the operator "+
			"marks it fixed, or by itself when it was CI staying red and those checks pass again.", l.Cause, l.Fix, l.Owner)
	case StallCode:
		return fmt.Sprintf("\n\nThis is a code stall (%s): %s; %s owns it.", l.Cause, l.Fix, l.Owner)
	}
	return ""
}

// HoldEventKinds are the events HeldOnRedCISetup reads: each stall event,
// and an operator's hold and a resume, which end or replace a stall's hold.
var HoldEventKinds = append(slices.Clone(StallEventKinds), EventHoldAsked, EventHeldByOperator, EventResumed)

// HeldOnRedCISetup is the label of the setup stall a ticket is held on now,
// when that stall was its CI staying red: only then does its checks
// passing again show the cause fixed. evs, oldest first, are its events of
// HoldEventKinds and of any resume a person asked. It reports
// false when the newest is not the stall's hold, as when the operator held
// it or it resumed since, when that stall was code, or when it was a
// setup cause CI does not show, such as Docker being out of reach.
func HeldOnRedCISetup(evs []store.Event) (StallLabel, bool) {
	if len(evs) == 0 || evs[len(evs)-1].Kind != EventStallHeld {
		return StallLabel{}, false
	}
	for i := len(evs) - 2; i >= 0; i-- {
		switch evs[i].Kind {
		case EventStalled:
			var b stallBody
			if json.Unmarshal([]byte(evs[i].Body), &b) != nil || b.Label.Class != StallSetup || b.Kind != HoldCI {
				return StallLabel{}, false
			}
			return b.Label, true
		case EventStallAsked:
		default:
			// An operator's hold, a resume, or another stall decision came
			// between the stall and this hold.
			return StallLabel{}, false
		}
	}
	return StallLabel{}, false
}

// StallLabelOf is the label of a ticket's newest stall in evs, oldest
// first; false when none carries one.
func StallLabelOf(evs []store.Event) (StallLabel, bool) {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Kind != EventStalled {
			continue
		}
		var b stallBody
		if json.Unmarshal([]byte(evs[i].Body), &b) == nil && b.Label.Class != "" {
			return b.Label, true
		}
	}
	return StallLabel{}, false
}
