package scheduler

import (
	"fmt"
	"strings"
)

// Wait is one ticket a waiting ticket waits on, and how, as "waits for its
// blocker DEV-1".
type Wait struct {
	Key  string
	Says string
}

// The words of a ticket queued behind its blockers or its conflict set,
// which the merge line reads back.
const (
	blockerWaitPrefix = "waits for its blocker "
	conflictWaitSep   = ": they share the surface "
	conflictWaitEnd   = " (a conflict set)"
)

// BlockerWaitText is why a ticket waits for its blockers keys:
// "waits for its blocker DEV-1, DEV-2".
func BlockerWaitText(keys []string) string {
	return blockerWaitPrefix + strings.Join(keys, ", ")
}

// ConflictWaitText is why a ticket waits for other, which shares surface
// with it in a conflict set.
func ConflictWaitText(other, surface string) string {
	return leaseWaitsFor + other + conflictWaitSep + surface + conflictWaitEnd
}

// PlanHolds reports whether waits says the plan holds the ticket back:
// behind its blockers or its conflict set.
func PlanHolds(waits string) bool {
	return strings.HasPrefix(waits, blockerWaitPrefix) || strings.HasSuffix(waits, conflictWaitEnd)
}

// WaitsOn are the tickets a waiting ticket's waits say it waits on, of
// every kind afm writes: to merge, its blockers, its conflict set, and a
// lease another holds. None when it waits on no ticket. The merge line
// follows them to find a wait that runs back to the pull request it would
// hold.
func WaitsOn(waits string) []Wait {
	if keys := WaitsToMerge(waits); keys != nil {
		return each(keys, "waits for %s to merge")
	}
	if keys := waitsInOtherRuns(waits); keys != nil {
		return each(keys, "waits for %s to merge")
	}
	if keys, ok := strings.CutPrefix(waits, blockerWaitPrefix); ok && keys != "" {
		return each(strings.Split(strings.ReplaceAll(keys, outsideRun, ""), ", "), blockerWaitPrefix+"%s")
	}
	if rest, ok := strings.CutSuffix(waits, conflictWaitEnd); ok {
		if other, surface, ok := strings.Cut(strings.TrimPrefix(rest, leaseWaitsFor), conflictWaitSep); ok && other != "" {
			return []Wait{{Key: other, Says: leaseWaitsFor + other + conflictWaitSep + surface}}
		}
	}
	return leaseWaits(waits)
}

// leaseWaits are the holders of the leases waits says a ticket waits for,
// as describeWaits wrote them.
func leaseWaits(waits string) []Wait {
	if !WaitsForLease(waits) {
		return nil
	}
	var out []Wait
	for _, part := range strings.Split(waits, "; ") {
		if _, holder, ok := strings.Cut(part, leaseHeldBy); ok && holder != "" {
			out = append(out, Wait{Key: holder, Says: part})
		}
	}
	return out
}

// each is a Wait for every key, said by format.
func each(keys []string, format string) []Wait {
	out := make([]Wait, len(keys))
	for i, k := range keys {
		out[i] = Wait{Key: k, Says: fmt.Sprintf(format, k)}
	}
	return out
}
