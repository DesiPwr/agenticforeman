package review

import (
	"context"
	"log/slog"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
)

// A gate reviewer may copy a not-run item from a stale pull request summary
// rather than from its own run: tickets were held on "check was
// not run", which names no check, while the gate's record showed every
// check ran and passed on the head, and afm suggested the gate_may_skip
// entry "check". Such an item is dropped rather than held.

// Dropped is a not-run item that did not hold the ticket because it names
// no check, or names only a check the gate ran and passed on the reviewed
// head, and why.
type Dropped struct {
	Item string `json:"item"`
	Why  string `json:"why"`
}

// The reasons an item is dropped.
const (
	droppedNoCheck = "it names no check"
	droppedPassed  = "the gate ran and passed it on the reviewed head: "
)

// markerItem begins a not-run item parseGate made from a marker flag, which
// the skill set itself, so it is never dropped.
const markerItem = "its marker says "

// dropUnheld takes out of v's not-run items those naming no check and those
// naming only a check in passed, the checks that passed on the reviewed
// head. An item naming a gate_must_run entry always stays.
func dropUnheld(v gateVerdict, mustRun []string, passed []gatenotes.Check) gateVerdict {
	var rest []string
	for _, item := range v.notRun {
		why, drop := dropReason(item, mustRun, passed)
		if !drop {
			rest = append(rest, item)
			continue
		}
		v.dropped = append(v.dropped, Dropped{Item: item, Why: why})
	}
	if len(v.dropped) > 0 {
		v.notRun, v.incomplete = rest, strings.Join(rest, "; ")
	}
	return v
}

// dropReason says whether item is dropped, and why.
func dropReason(item string, mustRun []string, passed []gatenotes.Check) (string, bool) {
	if strings.HasPrefix(item, markerItem) || names(item, mustRun) {
		return "", false
	}
	// The whole item, not only its words before a colon, says whether it
	// names a check: "not run: make test-integration" does.
	whole := subjectWords(withoutAsides(item))
	if len(whole) == 0 {
		// "could not run the full suite" names checks in general, which no
		// one passed check answers for.
		if isCouldNotRun(item) && !namesNothing(item) {
			return "", false
		}
		return droppedNoCheck, true
	}
	subject := subjectWords(subjectText(item))
	if len(subject) == 0 {
		subject = whole
	}
	for _, c := range passed {
		if covers(subjectWords(c.Name), subject) || covers(subjectWords(c.Command), subject) {
			return droppedPassed + c.Name, true
		}
	}
	return "", false
}

// passedOn are the checks in ran that passed on commit.
func passedOn(ran []gatenotes.Ran, commit string) []gatenotes.Check {
	var out []gatenotes.Check
	for _, r := range ran {
		if r.Passed && commit != "" && r.Commit == commit {
			out = append(out, gatenotes.Check{Name: r.Name, Command: r.Command})
		}
	}
	return out
}

// logDropped logs each dropped item, so the server log says why a gate
// went on past it.
func logDropped(ctx context.Context, key string, dropped []Dropped) {
	for _, d := range dropped {
		slog.InfoContext(ctx, "review gate: a not-run item did not hold the ticket", "ticket", key, "item", d.Item, "why", d.Why)
	}
}
