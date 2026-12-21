package scheduler

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/waitgraph"
)

// FormatCircularWaits is each circular wait afm met in the run, from its
// EventWaitRefused events oldest first, with the ticket that went on (or
// was held for a person) and the wait afm ended; "" for none.
func FormatCircularWaits(evs []store.Event) string {
	var b strings.Builder
	for _, ev := range evs {
		if ev.Kind == EventWaitRefused {
			fmt.Fprintf(&b, "  %s  %s\n", ev.Subject, ev.Body)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "\nCircular waits:\n" + b.String()
}

// FormatWaitPaths is each waiting ticket's wait as a path through the
// run's wait graph, to the ticket it ends on, which can move;
// "" when none of them waits on a ticket.
func FormatWaitPaths(g *waitgraph.Graph, tickets []store.Ticket) string {
	var b strings.Builder
	for _, t := range tickets {
		if t.Waits == "" {
			continue
		}
		if why, stuck := g.Stuck(t.Key); stuck {
			fmt.Fprintf(&b, "  %s  held for a person: %s\n", t.Key, why)
			continue
		}
		if path := waitgraph.PathText(g.Path(t.Key)); path != "" {
			fmt.Fprintf(&b, "  %s  %s\n", t.Key, path)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "\nWait graph:\n" + b.String()
}

// FormatStatus renders a run and its tickets as a table. Elapsed time runs to
// now for tickets still building or waiting for a merge, and to the last
// update for the rest. TO_PR is the time from start to the pull request
// opening, which leaves out the wait for a person to merge it.
func FormatStatus(run store.Run, tickets []store.Ticket, now time.Time) string {
	return FormatStatusReady(run, tickets, nil, now)
}

// ShownReady is the state status shows for a ticket in review whose pull
// request is ready to merge, so it does not read as waiting on review
const ShownReady = "ready"

// FormatStatusReady is FormatStatus with ready, the tickets in review whose
// pull request is ready to merge, shown as ShownReady.
func FormatStatusReady(run store.Run, tickets []store.Ticket, ready map[string]bool, now time.Time) string {
	var b strings.Builder
	version := run.Version
	if version == "" {
		version = "unknown"
	}
	fmt.Fprintf(&b, "Run %d: %s, %s, afm %s, started by %s at %s\n\n",
		run.ID, run.Epic, run.State, version, run.StartedBy, run.StartedAt.Local().Format("2 Jan 15:04"))
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "KEY\tSTATE\tBRANCH\tPR\tTO_PR\tELAPSED")
	var waiting []store.Ticket
	for _, t := range tickets {
		end := t.UpdatedAt
		if t.State == StateBuilding || t.State == StateReview {
			end = now
		}
		elapsed := formatElapsed(end.Sub(t.StartedAt))
		if t.State == StateQueued || t.State == StateMoved {
			elapsed = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", t.Key, shownState(t, ready), dash(t.Branch), prLabel(t.PR), toPR(t), elapsed)
		if t.Waits != "" {
			waiting = append(waiting, t)
		}
	}
	_ = w.Flush()
	if len(waiting) > 0 {
		b.WriteString("\nWaiting:\n")
		for _, t := range waiting {
			fmt.Fprintf(&b, "  %s  %s\n", t.Key, t.Waits)
		}
	}
	return b.String()
}

// shownState is t's state as status shows it: ShownReady for a ticket in
// review whose pull request is ready to merge, else StateText.
func shownState(t store.Ticket, ready map[string]bool) string {
	if t.State == StateReview && ready[t.Key] {
		return ShownReady
	}
	return StateText(t)
}

// StateText is t's state as a person reads it: a ticket moved to another
// run names that run, as "moved to run 9", since this run no longer holds
// it.
func StateText(t store.Ticket) string {
	if t.State == StateMoved {
		return fmt.Sprintf("moved to run %d", t.MovedTo)
	}
	return t.State
}

// toPR is "-" when the ticket has no pull request or its opening time was
// never recorded.
func toPR(t store.Ticket) string {
	if t.PR == 0 || t.PROpenedAt.IsZero() {
		return "-"
	}
	return formatElapsed(t.PROpenedAt.Sub(t.StartedAt))
}

func formatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Truncate(time.Minute)
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

func prLabel(n int) string {
	if n == 0 {
		return "-"
	}
	return fmt.Sprintf("#%d", n)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
