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

// asTicketsHave is each of criteria as the first of keys that has it reads
// it, so it moves with its links and marks; one on none stays as quoted.
func asTicketsHave(ctx context.Context, g ticketGetter, criteria []string, keys ...string) []string {
	out := slices.Clone(criteria)
	var lists [][]string
	for _, key := range keys {
		if key == "" {
			continue
		}
		// One that cannot be read is reported by the step that needs it.
		if t, err := g.Get(ctx, key); err == nil {
			lists = append(lists, tracker.CriteriaItems(t.Description))
		}
	}
	for i, c := range out {
		for _, items := range lists {
			if found, err := tracker.FindQuoted(items, c); err == nil {
				out[i] = found
				break
			}
		}
	}
	return out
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

// reportFailedActions says on each of d's tickets, once, that the chosen
// option's tracker changes failed and what to do by hand.
func (s *Scheduler) reportFailedActions(ctx context.Context, d store.PersonDecision, err error) {
	if d.ApplyError == unappliedWhy(d, err) {
		return
	}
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
	for _, key := range d.Tickets {
		s.comment(ctx, key, fmt.Sprintf("afm could not apply decision %d's tracker changes: %v.\n\nThe decision is open again in afm's inbox, and afm does not try it again until it is answered. "+
			"To do it by hand instead: %s. Then answer option %d again%s: afm sees what is done and carries on.", d.ID, err, strings.Join(todo, "; "), d.Answer, note))
	}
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
