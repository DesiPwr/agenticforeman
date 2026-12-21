package app

import (
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// runUsage is a run's agent usage as the report gives it: by ticket and
// role, per ticket, and in total.
type runUsage struct {
	rows    []api.Usage
	tickets []api.Usage
	total   api.Usage
}

// sumUsage groups the store's totals, which come sorted by ticket then role,
// so each ticket's sum follows its rows. The lists start empty, not nil, so
// a run with no usage reports [] rather than null.
func sumUsage(totals []store.UsageTotal) runUsage {
	u := runUsage{rows: []api.Usage{}, tickets: []api.Usage{}}
	for _, t := range totals {
		row := toUsage(t)
		u.rows = append(u.rows, row)
		if n := len(u.tickets); n == 0 || u.tickets[n-1].Ticket != t.Ticket {
			u.tickets = append(u.tickets, api.Usage{Ticket: t.Ticket})
		}
		last := &u.tickets[len(u.tickets)-1]
		*last = addUsage(*last, row)
		u.total = addUsage(u.total, row)
	}
	return u
}

func toUsage(t store.UsageTotal) api.Usage {
	return api.Usage{
		Ticket: t.Ticket, Role: t.Role, Turns: t.Turns,
		InputTokens: t.Tokens.Input, CacheWriteTokens: t.Tokens.CacheWrite, CacheReadTokens: t.Tokens.CacheRead,
		OutputTokens: t.Tokens.Output, CostUSD: t.Tokens.CostUSD,
	}
}

// addUsage adds o's counts to u, keeping u's ticket and role.
func addUsage(u, o api.Usage) api.Usage {
	u.Turns += o.Turns
	u.InputTokens += o.InputTokens
	u.CacheWriteTokens += o.CacheWriteTokens
	u.CacheReadTokens += o.CacheReadTokens
	u.OutputTokens += o.OutputTokens
	u.CostUSD += o.CostUSD
	return u
}

// write lays the usage out as a table: each ticket's sum, its roles indented
// under it, then the run's total.
func (u runUsage) write(w io.Writer) {
	if len(u.rows) == 0 {
		_, _ = fmt.Fprintln(w, "\nNo agent usage recorded.")
		return
	}
	_, _ = fmt.Fprintln(w, "\nAgent usage")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TICKET\tTURNS\tINPUT\tCACHE_WRITE\tCACHE_READ\tOUTPUT\tCOST")
	for _, t := range u.tickets {
		label := t.Ticket
		if label == "" {
			label = "(no ticket)"
		}
		usageLine(tw, label, t)
		for _, r := range u.rows {
			if r.Ticket == t.Ticket {
				usageLine(tw, "  "+r.Role, r)
			}
		}
	}
	usageLine(tw, "Total", u.total)
	_ = tw.Flush()
}

func usageLine(w io.Writer, label string, u api.Usage) {
	_, _ = fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%d\t%d\t$%.2f\n", label, u.Turns, u.InputTokens, u.CacheWriteTokens,
		u.CacheReadTokens, u.OutputTokens, u.CostUSD)
}
