package review

import (
	"regexp"
	"strings"
)

// A gate reviewer may not edit files, so it can never re-run a builder's
// mutation proof (break the code once, see the new test fail). Reported as
// not run, such a check held the ticket on a decision nobody could act on,
// and a reworded one held it again. An item
// whose only reason is that ban is left to the builder's evidence instead.

// editBan is a reason saying the gate may not edit files.
var editBan = regexp.MustCompile(`(?i)` +
	// "may not edit files", "cannot change any files", "no permission to modify the files"
	`\b(?:no|not|never|cannot|can't|without)\b[^.;()]{0,40}?\b(?:edit|edits|editing|change|changes|changing|modify|modifying|write|writing)\b[^.;()]{0,20}?\bfiles?\b|` +
	// "no file changes allowed", "no file edits"
	`\bno files? (?:edits?|changes?|modifications?|writes?)\b|` +
	// "needs a file edit, which the reviewer may not make"
	`\bfiles? (?:edits?|changes?)\b[^.;()]{0,40}?\b(?:may not|must not|cannot|can't|not allowed|not permitted)\b`)

// otherBlocker is a reason other than the edit ban: with one, the item is
// not the gate's ban alone and holds as any other.
var otherBlocker = regexp.MustCompile(`(?i)\b(?:unavailable|not available|unreachable|out of reach|timed out|time limit|` +
	`refused|no access|not installed|no shell|no network|offline)\b`)

// needsEditOnly says whether item's only reason for not being run is that
// the gate may not edit files: its bracketed asides when it has any, as
// they say why, or else the whole item.
func needsEditOnly(item string) bool {
	reason := strings.Join(aside.FindAllString(item, -1), " ")
	if reason == "" {
		reason = item
	}
	return editBan.MatchString(reason) && !otherBlocker.MatchString(reason)
}

// leaveToEvidence takes out of v's not-run items those whose only reason is
// the edit ban, as left to the builder's evidence, so they neither hold the
// ticket nor are offered for skipping. An item naming a gate_must_run check
// stays, as a must-run check never needs the gate to edit.
func leaveToEvidence(v gateVerdict, mustRun []string) gateVerdict {
	var rest []string
	for _, item := range v.notRun {
		if needsEditOnly(item) && !names(item, mustRun) {
			v.evidence = append(v.evidence, item)
			continue
		}
		rest = append(rest, item)
	}
	if len(v.evidence) > 0 {
		v.notRun, v.incomplete = rest, strings.Join(rest, "; ")
	}
	return v
}
