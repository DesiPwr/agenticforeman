package scheduler

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// asTicketsHave is each of criteria as a ticket reads it, so it moves with
// its links and marks; one found nowhere stays as quoted. What an earlier
// try removed comes first, then any ticket's exact match, and only then one
// that reads like the quote, so a look-alike is not taken for a criterion
// that is elsewhere as quoted. After a failure the person was told to put
// it on the targets, so their look-alikes come before the source's.
func asTicketsHave(ctx context.Context, g ticketGetter, criteria, removed []string, failedBefore bool, from string, targets ...string) []string {
	keys := append([]string{from}, targets...)
	lists := criteriaLists(ctx, g, keys)
	loose := lists
	if failedBefore {
		loose = append(criteriaLists(ctx, g, targets), criteriaLists(ctx, g, []string{from})...)
	}
	out := slices.Clone(criteria)
	for i, c := range out {
		found, ok := findIn([][]string{removed}, c, tracker.FindQuoted)
		if !ok {
			found, ok = findIn(lists, c, tracker.FindCriterion)
		}
		if !ok {
			found, ok = findIn(loose, c, tracker.FindQuoted)
		}
		if ok {
			out[i] = found
		}
	}
	return out
}

// criteriaLists are the criteria of each of keys that can be read; one that
// cannot is reported by the step that needs it.
func criteriaLists(ctx context.Context, g ticketGetter, keys []string) [][]string {
	var lists [][]string
	for _, key := range keys {
		if key == "" {
			continue
		}
		if t, err := g.Get(ctx, key); err == nil {
			lists = append(lists, tracker.CriteriaItems(t.Description))
		}
	}
	return lists
}

// findIn is the item of the first of lists that find finds c in.
func findIn(lists [][]string, c string, find func([]string, string) (string, error)) (string, bool) {
	for _, items := range lists {
		if found, err := find(items, c); err == nil {
			return found, true
		}
	}
	return "", false
}

// filedNote finds the ticket keys a person's note says they filed.
var filedNote = regexp.MustCompile(`(?i)\bfiled\s+([\w#/.-]*\d)`)

// handFiled is the ticket a person filed for act after afm could not, as
// their note names it; "" when the note names none. One that carries none
// of them is an error, so afm never files a second ticket beside theirs.
// Only a decision that failed to apply is read so.
func handFiled(ctx context.Context, g ticketGetter, d store.PersonDecision, act store.TrackerAction) (string, error) {
	if d.ApplyError == "" {
		return "", nil
	}
	var named []string
	for _, m := range filedNote.FindAllStringSubmatch(d.Note, -1) {
		if key := m[1]; key != act.From && onTicket(ctx, g, key, act.Criteria) == nil {
			return key, nil
		}
		named = append(named, m[1])
	}
	if len(named) == 0 {
		return "", nil
	}
	return "", fmt.Errorf("the note says %s was filed, but none of them has the criteria %s", strings.Join(named, ", "), quoted(act.Criteria))
}

// actionsByHand says how a person makes the chosen option's tracker changes
// themselves, and how to answer the decision once they have.
func (s *Scheduler) actionsByHand(ctx context.Context, d store.PersonDecision) string {
	var todo []string
	note := ""
	for i, act := range d.Actions {
		if act.Option != d.Answer {
			continue
		}
		filed := ""
		if act.Files() {
			filed = s.actionFiled(ctx, d.ID, i+1)
		}
		todo = append(todo, actionByHand(act, filed))
		if act.Files() && filed == "" {
			note = ` with the note "filed KEY", KEY being the ticket you filed (one "filed KEY" for each)`
		}
	}
	return fmt.Sprintf("To do it by hand instead: %s. Then answer option %d again%s: afm sees what is done and carries on.",
		strings.Join(todo, "; "), d.Answer, note)
}

// actionByHand says how a person makes one action's changes; filed is the
// ticket afm filed for it already, "" for none.
func actionByHand(act store.TrackerAction, filed string) string {
	what := quoted(act.Criteria)
	off := ""
	if act.From != "" {
		off = " and take them off " + act.From
	}
	switch {
	case filed != "":
		return fmt.Sprintf("see that %s, which afm filed, has the criteria %s%s", filed, what, off)
	case act.Files():
		return fmt.Sprintf("file a ticket titled %q with the criteria %s%s", act.Title, what, off)
	}
	return fmt.Sprintf("add the criteria %s to %s%s", what, act.To, off)
}
