package app

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/resources"
)

// page lays the report out: textPage for a terminal, markdownPage for a
// chat. Both say the same things in the same order.
type page interface {
	title(head, sub string) string
	section(name string) string
	group(name string) string
	item(key, text string) string
	table(head []string, rows [][]string) string
}

// reportPage is the morning report: what needs a person, each ticket's line,
// then the run's totals, its plan usage and its performance.
func reportPage(rep api.Report, p page, now time.Time) string {
	r := rep.Run
	var b strings.Builder
	b.WriteString(p.title(fmt.Sprintf("Run %d: %s", r.ID, r.Epic), fmt.Sprintf("%s, afm %s, started by %s at %s",
		r.State, cmp.Or(r.Version, "unknown"), r.StartedBy, r.StartedAt.Local().Format("2 Jan 15:04"))))
	b.WriteString(needsYou(rep, p, now))
	b.WriteString(p.section("Tickets"))
	b.WriteString(ticketTable(rep.Lines, p))
	b.WriteString(p.section("Totals"))
	b.WriteString(totals(rep, p))
	b.WriteString(performancePage(rep.Performance, p))
	return b.String()
}

func needsYou(rep api.Report, p page, now time.Time) string {
	var b strings.Builder
	b.WriteString(p.section("Needs you"))
	if len(rep.Ready)+len(rep.Held)+len(rep.Stalled)+len(rep.Questions) == 0 {
		b.WriteString(p.item("", "Nothing needs you."))
		return b.String()
	}
	if len(rep.Ready) > 0 {
		b.WriteString(p.group("Pull requests to merge"))
		for _, r := range rep.Ready {
			b.WriteString(p.item(r.Ticket, fmt.Sprintf("#%d, %s%s: approve it, then afm merge %s", r.PR, ciLabel(r.CI), openFor(r.OpenedAt, now), r.Ticket)))
		}
	}
	if len(rep.Held) > 0 {
		b.WriteString(p.group("Held"))
		for _, h := range rep.Held {
			b.WriteString(p.item(h.Ticket, h.Reason+whereKept(h)))
		}
	}
	if len(rep.Stalled) > 0 {
		b.WriteString(p.group("Stalled"))
		for _, h := range rep.Stalled {
			b.WriteString(p.item(h.Ticket, h.Reason+whereKept(h)))
		}
	}
	if len(rep.Questions) > 0 {
		b.WriteString(p.group("Open questions"))
		for _, q := range rep.Questions {
			b.WriteString(p.item(q.From, fmt.Sprintf("%s (#%d; answer with afm say %s)", q.Body, q.ID, q.From)))
		}
	}
	return b.String()
}

func ciLabel(ci string) string {
	if ci == "" {
		return "CI not read yet"
	}
	return "CI " + ci
}

func openFor(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	return ", open " + elapsed(now.Sub(at))
}

// whereKept says where a ticket's work is, so a person can pick it up. Kept
// is the scheduler's own sentence (the worktree and recovery ref, why the
// ref failed, or that no worktree was made), so it is quoted as it is; only
// an event that named a ref and no sentence falls back to the ref.
func whereKept(h api.HeldTicket) string {
	switch {
	case h.Kept != "":
		return ". Its work: " + h.Kept
	case h.Ref != "":
		return ". Its work: recovery ref " + h.Ref
	}
	return ""
}

func ticketTable(lines []api.TicketLine, p page) string {
	if len(lines) == 0 {
		return p.item("", "No tickets.")
	}
	rows := make([][]string, len(lines))
	for i, l := range lines {
		rows[i] = []string{l.Ticket, l.State, prRef(l.PR), dashIfZero(l.TimeToPR != 0, elapsed(l.TimeToPR)),
			fmt.Sprint(l.ReviewRounds), fmt.Sprint(l.CIRounds), fmt.Sprintf("$%.2f", l.CostUSD),
			dashIfZero(l.PeakMemory != 0, resources.FormatBytes(l.PeakMemory))}
	}
	return p.table([]string{"Ticket", "State", "PR", "To PR", "Reviews", "CI rounds", "Cost", "Peak memory"}, rows)
}

func totals(rep api.Report, p page) string {
	var counts []string
	for _, s := range slices.Sorted(maps.Keys(rep.States)) {
		counts = append(counts, fmt.Sprintf("%d %s", rep.States[s], s))
	}
	tickets := fmt.Sprintf("%d tickets", len(rep.Tickets))
	if len(counts) > 0 {
		tickets += ": " + strings.Join(counts, ", ")
	}
	u := rep.TotalUsage
	var b strings.Builder
	b.WriteString(p.item("", tickets))
	b.WriteString(p.item("", fmt.Sprintf("%d events", rep.Events)))
	b.WriteString(p.item("", fmt.Sprintf("$%.2f over %d agent turns (%d input, %d cache write, %d cache read, %d output tokens)",
		u.CostUSD, u.Turns, u.InputTokens, u.CacheWriteTokens, u.CacheReadTokens, u.OutputTokens)))
	b.WriteString(p.item("", planLine(rep.PlanStart, rep.PlanEnd)))
	return b.String()
}

func planLine(start, end *api.PlanReading) string {
	if start == nil || end == nil {
		return "No plan usage reported."
	}
	return fmt.Sprintf("Plan usage %.0f%% at start, %.0f%% at end (weekly %.0f%% to %.0f%%)",
		start.Current*100, end.Current*100, start.Weekly*100, end.Weekly*100)
}

func prRef(n int) string {
	if n == 0 {
		return "-"
	}
	return fmt.Sprintf("#%d", n)
}

func dashIfZero(ok bool, s string) string {
	if !ok {
		return "-"
	}
	return s
}

// textPage is the report for a terminal: indented groups and aligned
// columns.
type textPage struct{}

func (textPage) title(head, sub string) string { return head + ", " + sub + "\n" }
func (textPage) section(name string) string    { return "\n" + name + "\n" }
func (textPage) group(name string) string      { return "  " + name + "\n" }

func (textPage) item(key, text string) string {
	if key == "" {
		return "  " + text + "\n"
	}
	return "    " + key + "  " + text + "\n"
}

func (textPage) table(head []string, rows [][]string) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, strings.ToUpper(strings.Join(head, "\t")))
	for _, r := range rows {
		_, _ = fmt.Fprintln(w, strings.Join(r, "\t"))
	}
	_ = w.Flush()
	return b.String()
}

// markdownPage is the report as a Markdown page to paste into a chat.
type markdownPage struct{}

func (markdownPage) title(head, sub string) string { return "# " + head + "\n\n" + sub + "\n" }
func (markdownPage) section(name string) string    { return "\n## " + name + "\n" }
func (markdownPage) group(name string) string      { return "\n### " + name + "\n\n" }

func (markdownPage) item(key, text string) string {
	if key == "" {
		return "- " + oneLine(text) + "\n"
	}
	return "- **" + oneLine(key) + "**: " + oneLine(text) + "\n"
}

func (markdownPage) table(head []string, rows [][]string) string {
	var b strings.Builder
	b.WriteString("| " + strings.Join(head, " | ") + " |\n")
	b.WriteString(strings.Repeat("| --- ", len(head)) + "|\n")
	for _, r := range rows {
		cells := make([]string, len(r))
		for i, c := range r {
			cells[i] = strings.ReplaceAll(oneLine(c), "|", `\|`)
		}
		b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
	}
	return b.String()
}

// oneLine keeps an agent's text from breaking the page: a newline would end
// the list item or table row, so runs of white space become one space.
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\r", "")), " ")
}
