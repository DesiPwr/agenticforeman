package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// showLedger prints every clause with what carries it, its text, and any
// draft flagged against it, then the counts and what holds the intake back.
func showLedger(ctx context.Context, c *api.Client, w io.Writer, id int64) error {
	l, err := c.IntakeLedger(ctx, id)
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call
	}
	var b strings.Builder
	count := map[string]int{}
	for _, r := range l.Rows {
		count[r.Status]++
		fmt.Fprintf(&b, "%s  %s\n    %s\n", r.Clause.ID, rowStatus(r), wording(r.Clause))
		for _, f := range r.Flags {
			fmt.Fprintf(&b, "    flagged: %s %q: %s\n", f.Draft, f.Criterion, f.Why)
		}
	}
	fmt.Fprintf(&b, "Ledger: %d carried, %d nothing to build, %d deferred, %d uncarried, %d flagged.\n",
		count["carried"], count["nothing"], count["deferred"], count["uncarried"], len(l.Flagged))
	if n := len(l.Uncarried); n > 0 {
		fmt.Fprintf(&b, "Intake %d cannot move on while %d %s uncarried: %s.\n"+
			"Carry each in a draft, or mark it with afm intake mark <clause-id> nothing|deferred --reason <why>.\n",
			id, n, plural(n, "clause is", "clauses are"), strings.Join(l.Uncarried, ", "))
	} else {
		b.WriteString("Every clause is carried, nothing to build or deferred.\n")
	}
	return say(w, "%s", b.String())
}

// rowStatus is what carries a clause, in words.
func rowStatus(r api.LedgerRow) string {
	switch r.Status {
	case "carried":
		return "carried by " + strings.Join(append(append([]string{}, r.Drafts...), r.Tickets...), ", ")
	case "nothing":
		return "nothing to build: " + r.Reason
	case "deferred":
		return "deferred: " + r.Reason
	}
	return r.Status
}

// parseIntakeMark reads `afm intake mark <clause-id> nothing|deferred
// --reason <why>`. The reason is required here as in the store, so a
// mark nobody can revisit is refused before it is sent.
func (a App) parseIntakeMark(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm intake mark", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.Usage = func() { fmt.Fprintln(a.Stderr, intakeUsage); fs.PrintDefaults() }
	var e api.LedgerEntry
	fs.StringVar(&e.Reason, "reason", "", "why there is nothing to build, or why it is deferred (required)")
	if err := fs.Parse(interspersed(args)); err != nil {
		return nil, errUsage
	}
	if fs.NArg() != 2 || strings.TrimSpace(e.Reason) == "" || (fs.Arg(1) != "nothing" && fs.Arg(1) != "deferred") {
		fs.Usage()
		return nil, errUsage
	}
	e.Clause, e.State = fs.Arg(0), fs.Arg(1)
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		if err := c.SetLedger(ctx, e); err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return say(w, "%s is %s.\n", e.Clause, rowStatus(api.LedgerRow{Status: e.State, Reason: e.Reason}))
	}, nil
}
