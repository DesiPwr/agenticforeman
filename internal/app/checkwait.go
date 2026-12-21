package app

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// longWait is the shortest wait of a check on builder commands the
// timeline shows: a check often waits a second or two on a command that
// was finishing, and only a long wait is time a ticket lost.
const longWait = 30 * time.Second

// readWait is a check_waited event's wait, and false for any other event.
func readWait(e store.Event) (checkoutput.Wait, bool) {
	var w checkoutput.Wait
	if e.Kind != checkoutput.EventWaited || json.Unmarshal([]byte(e.Body), &w) != nil {
		return w, false
	}
	return w, true
}

func waited(w checkoutput.Wait) time.Duration {
	return (time.Duration(w.WaitedMS) * time.Millisecond).Round(time.Second)
}

// ticketWaits is one ticket's checks' waits on its builder's commands.
type ticketWaits struct {
	ticket  string
	total   time.Duration
	count   int
	longest checkoutput.Wait
}

// writeWaits is the report's table of how long each ticket's checks waited
// on its builder's shell commands, most first, or nothing when none did.
func writeWaits(w io.Writer, evs []store.Event) {
	byTicket := map[string]*ticketWaits{}
	for _, e := range evs {
		wt, ok := readWait(e)
		if !ok {
			continue
		}
		key := cmp.Or(wt.Ticket, e.Subject)
		tw := byTicket[key]
		if tw == nil {
			tw = &ticketWaits{ticket: key}
			byTicket[key] = tw
		}
		tw.total += waited(wt)
		tw.count++
		if wt.WaitedMS > tw.longest.WaitedMS {
			tw.longest = wt
		}
	}
	if len(byTicket) == 0 {
		return
	}
	rows := slices.SortedFunc(maps.Values(byTicket), func(a, b *ticketWaits) int {
		return cmp.Or(cmp.Compare(b.total, a.total), strings.Compare(a.ticket, b.ticket))
	})
	_, _ = fmt.Fprintln(w, "\nChecks waiting on builder commands")
	tab := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tab, "TICKET\tTOTAL\tWAITS\tLONGEST")
	for _, r := range rows {
		longest := waited(r.longest).String()
		if len(r.longest.Commands) > 0 {
			longest += " (" + r.longest.Commands[0].Command + ")"
		}
		_, _ = fmt.Fprintf(tab, "%s\t%s\t%d\t%s\n", r.ticket, r.total, r.count, longest)
	}
	_ = tab.Flush()
}

// waitStep is a check's long wait on the builder's shell commands.
func waitStep(e store.Event) (api.TimelineStep, bool) {
	w, ok := readWait(e)
	if !ok || waited(w) < longWait {
		return api.TimelineStep{}, false
	}
	cmds := make([]string, len(w.Commands))
	for i, c := range w.Commands {
		cmds[i] = c.Command
	}
	detail := fmt.Sprintf("%s waited %s for: %s", w.Check, waited(w), strings.Join(cmds, "; "))
	return step("held", "Check waited on a builder command", detail), true
}
