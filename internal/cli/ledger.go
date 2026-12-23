package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// writeDelta prints what a delta found: the changed, added and removed
// clauses, the proposals for a person to approve and what afm recommends.
func writeDelta(w io.Writer, d api.IntakeDoc) error {
	var b strings.Builder
	dl := d.Delta
	fmt.Fprintf(&b, "Took in %s v%s for %s as intake %d: %d clauses, compared with v%s.\n", d.Name, d.Version, d.Epic, d.ID, d.Clauses, d.DeltaFrom)
	fmt.Fprintf(&b, "%d clauses unchanged keep their ledger entries.\n", dl.Unchanged)
	if len(dl.Changed) > 0 {
		b.WriteString("\nChanged:\n")
		for _, c := range dl.Changed {
			fmt.Fprintf(&b, "  %s -> %s\n    was: %s\n    now: %s\n", c.Old.ID, c.New.ID, wording(c.Old), wording(c.New))
		}
	}
	clauseList(&b, "Added", dl.Added)
	clauseList(&b, "Removed", dl.Removed)
	if len(dl.Proposals) > 0 {
		fmt.Fprintf(&b, "\nProposals (approve each with afm intake approve <id>; see them with afm intake proposals %d):\n", d.ID)
		for _, p := range dl.Proposals {
			fmt.Fprintf(&b, "  %d  %s\n", p.ID, proposalText(p))
		}
	}
	if len(dl.Report) > 0 {
		b.WriteString("\nRecommended (nothing has changed in the tracker):\n")
		for _, r := range dl.Report {
			c := r.New
			if c == nil {
				c = r.Old
			}
			carried := ""
			if len(r.Tickets) > 0 {
				carried = " (" + strings.Join(r.Tickets, ", ") + ")"
			}
			fmt.Fprintf(&b, "  %s%s: %s, %s\n", c.ID, carried, r.Recommendation, r.Why)
		}
	}
	return say(w, "%s", b.String())
}

func clauseList(b *strings.Builder, title string, cs []api.Clause) {
	if len(cs) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s:\n", title)
	for _, c := range cs {
		fmt.Fprintf(b, "  %s  %s\n", c.ID, wording(c))
	}
}

func wording(c api.Clause) string {
	if c.Label == "" {
		return c.Text
	}
	return c.Label + ": " + c.Text
}

// carriedBy is what carries a clause, after two spaces, or empty when the
// ledger has nothing for it.
func carriedBy(es []api.LedgerEntry) string {
	if len(es) == 0 {
		return ""
	}
	parts := make([]string, len(es))
	for i, e := range es {
		parts[i] = e.Ticket
		if e.Ticket == "" {
			parts[i] = e.State + ": " + e.Reason
		}
	}
	return "  [" + strings.Join(parts, "; ") + "]"
}

// proposalText is a proposal in one line.
func proposalText(p api.Proposal) string {
	switch p.Kind {
	case "edit":
		return fmt.Sprintf("edit %s: %s -> %s", p.Ticket, p.OldClause, p.NewClause)
	case "remove":
		return fmt.Sprintf("remove %s from %s", p.OldClause, p.Ticket)
	}
	if p.Ticket != "" {
		return fmt.Sprintf("new ticket for %s: %s", p.NewClause, p.Ticket)
	}
	return fmt.Sprintf("new ticket for %s: %s", p.NewClause, p.NewText)
}

func (a App) parseIntakeCarry(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm intake carry", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.Usage = func() { fmt.Fprintln(a.Stderr, intakeUsage); fs.PrintDefaults() }
	remove := fs.Bool("remove", false, "take the ticket off the clause's carriers; a clause left with none is uncarried")
	if err := fs.Parse(interspersed(args)); err != nil || fs.NArg() != 2 {
		if err == nil {
			fs.Usage()
		}
		return nil, errUsage
	}
	e := api.LedgerEntry{Clause: fs.Arg(0), Ticket: fs.Arg(1), State: "carried", Remove: *remove}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		if err := c.SetLedger(ctx, e); err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if e.Remove {
			return say(w, "%s no longer carries %s.\n", e.Ticket, e.Clause)
		}
		return say(w, "%s carries %s.\n", e.Ticket, e.Clause)
	}, nil
}

func (a App) parseIntakeProposals(args []string) (apiCall, error) {
	id, ok := a.intakeID(args, "afm intake proposals", "an intake id")
	if !ok {
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		ps, err := c.IntakeProposals(ctx, id)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if len(ps) == 0 {
			return say(w, "No proposals.\n")
		}
		for _, p := range ps {
			state := p.State
			if p.Reason != "" {
				state += ": " + p.Reason
			}
			if err := say(w, "%d  %s  %s\n", p.ID, proposalText(p), state); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

func (a App) parseIntakeApprove(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm intake approve", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.Usage = func() { fmt.Fprintln(a.Stderr, intakeUsage); fs.PrintDefaults() }
	var r api.ApproveRequest
	fs.StringVar(&r.Ticket, "ticket", "", "the ticket that carries a new clause (for a new-ticket proposal)")
	if err := fs.Parse(interspersed(args)); err != nil {
		return nil, errUsage
	}
	id, ok := a.intakeID(fs.Args(), "afm intake approve", "a proposal id")
	if !ok {
		return nil, errUsage
	}
	r.By = a.getenv("USER")
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		p, err := c.ApproveProposal(ctx, id, r)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		carries := fmt.Sprintf("%s carries %s.", p.Ticket, cmp.Or(p.Carried, p.NewClause))
		if p.NewClause == "" {
			carries = fmt.Sprintf("%s no longer carries %s.", p.Ticket, p.OldClause)
		}
		if p.Next != 0 {
			carries += fmt.Sprintf("\nA later version changed it again: proposal %d asks %s to take that.", p.Next, p.Ticket)
		}
		return say(w, "Approved proposal %d: %s\n%s", p.ID, carries, trackerLines(p))
	}, nil
}

// trackerLines say what approving p did in the tracker, one line each.
func trackerLines(p api.Proposal) string {
	t := p.Tracker
	if t == nil || t.Action == api.TrackerNone && t.Problem == "" {
		return ""
	}
	var lines []string
	switch t.Action {
	case api.TrackerUpdated:
		if t.Problem == "" {
			lines = append(lines, fmt.Sprintf("Rewrote %s's criteria in the tracker (%s), read them back, and commented the change.", p.Ticket, t.Status))
		} else {
			lines = append(lines, fmt.Sprintf("Tried to rewrite %s's criteria in the tracker (%s).", p.Ticket, t.Status))
		}
	case api.TrackerFollowUp:
		lines = append(lines, fmt.Sprintf("%s is started or finished (%s), so it was not edited.", p.Ticket, t.Status))
	case api.TrackerCommented:
		lines = append(lines, fmt.Sprintf("Commented the change on %s.", p.Ticket))
	}
	if t.Created != "" {
		lines = append(lines, fmt.Sprintf("Created %s in the tracker.", t.Created))
	}
	if t.Unassigned != "" {
		lines = append(lines, t.Unassigned)
	}
	if t.Drop != "" {
		lines = append(lines, fmt.Sprintf("Proposed dropping its criterion %q; nothing was deleted.", t.Drop))
	}
	if t.Told {
		lines = append(lines, "Its builder was told.")
	}
	if t.Problem != "" {
		lines = append(lines, "Left for a person: "+t.Problem)
	}
	return strings.Join(lines, "\n") + "\n"
}

// intakeID is args' one positive id, or false once usage is printed.
func (a App) intakeID(args []string, cmd, what string) (int64, bool) {
	if len(args) != 1 {
		fmt.Fprintln(a.Stderr, intakeUsage)
		return 0, false
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id <= 0 {
		fmt.Fprintf(a.Stderr, "%s: %q is not %s\n", cmd, args[0], what)
		return 0, false
	}
	return id, true
}
