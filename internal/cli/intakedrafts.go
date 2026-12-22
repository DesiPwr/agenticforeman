package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

const draftsUsage = `Usage: afm intake drafts <id>
       afm intake drafts approve <id> [<draft>...] [--team <key>] [--pack <dir>]
       afm intake drafts drop <id> <draft>...
       afm intake drafts edit <id> <draft> --title <title> --criterion <text> [--criterion <text>...] [--description <markdown>] [--not-depends-on <draft>...]
       afm intake drafts create <id> [--team <key>] [--pack <dir>]

approve with no drafts approves every draft still waiting, then creates the
approved ones in the tracker under the epic. Nothing is created while any
draft waits for a person; create retries after a failed try.`

// parseDrafts reads afm intake drafts: the list, or a decision on drafts,
// or their creation.
func (a App) parseDrafts(args []string) (apiCall, error) {
	if len(args) == 0 {
		return a.draftUsage("")
	}
	switch args[0] {
	case "approve", "create":
		return a.parseDraftCreate(args[0], args[1:])
	case "drop":
		return a.parseDraftDrop(args[1:])
	case "edit":
		return a.parseDraftEdit(args[1:])
	}
	return a.parseDraftList(args)
}

func (a App) draftUsage(problem string) (apiCall, error) {
	if problem != "" {
		fmt.Fprintf(a.Stderr, "afm intake drafts: %s\n", problem)
	}
	fmt.Fprintln(a.Stderr, draftsUsage)
	return nil, errUsage
}

// draftIntakeArg reads an intake id.
func (a App) draftIntakeArg(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		_, err = a.draftUsage(fmt.Sprintf("%q is not an intake id", s))
		return 0, err
	}
	return id, nil
}

func (a App) parseDraftList(args []string) (apiCall, error) {
	if len(args) != 1 {
		return a.draftUsage("")
	}
	id, err := a.draftIntakeArg(args[0])
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		ds, err := c.IntakeDrafts(ctx, id)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "DRAFT\tSTATE\tTICKET\tTITLE\tCLAUSES")
		for _, d := range ds {
			ticket := d.Ticket
			if ticket == "" {
				ticket = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", d.ID, d.State, ticket, d.Summary, strings.Join(d.Clauses, ", "))
		}
		if err := tw.Flush(); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		return nil
	}, nil
}

// parseDraftCreate reads approve and create. approve naming drafts
// approves just those; with none, or create, it creates.
func (a App) parseDraftCreate(name string, args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm intake drafts "+name, flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	o := api.CreateOptions{By: a.getenv("USER")}
	fs.StringVar(&o.Team, "team", "", "tracker team to create the tickets in (default: the pack's)")
	fs.StringVar(&o.Pack, "pack", "", "the pack whose tracker and statuses to use (default: the server's)")
	if err := fs.Parse(interspersed(args)); err != nil || fs.NArg() == 0 || (name == "create" && fs.NArg() != 1) {
		return a.draftUsage("")
	}
	id, err := a.draftIntakeArg(fs.Arg(0))
	if err != nil {
		return nil, err
	}
	if named := fs.Args()[1:]; len(named) > 0 {
		return decideEach(id, named, api.DraftDecision{Action: api.DraftApprove, By: o.By}, o), nil
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		call := c.CreateIntakeTickets
		if name == "approve" {
			call = c.ApproveIntake
		}
		res, err := call(ctx, id, o)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return printCreated(w, res)
	}, nil
}

func (a App) parseDraftDrop(args []string) (apiCall, error) {
	if len(args) < 2 {
		return a.draftUsage("")
	}
	id, err := a.draftIntakeArg(args[0])
	if err != nil {
		return nil, err
	}
	by := a.getenv("USER")
	return decideEach(id, args[1:], api.DraftDecision{Action: api.DraftDrop, By: by}, api.CreateOptions{By: by}), nil
}

func (a App) parseDraftEdit(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm intake drafts edit", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	d := api.DraftDecision{Action: api.DraftEdit, By: a.getenv("USER")}
	criteria, unlink := &listFlag{}, &listFlag{}
	fs.StringVar(&d.Title, "title", "", "the draft's new title (required)")
	fs.Var(criteria, "criterion", "an acceptance criterion; repeat for each. They replace the draft's (required)")
	fs.Var(unlink, "not-depends-on", "a draft this one no longer depends on, such as one dropped; repeat for each. The rest stay")
	desc := fs.String("description", "", "the rest of the ticket in Markdown, replacing the draft's; left out, the draft keeps its own")
	if err := fs.Parse(interspersed(args)); err != nil || fs.NArg() != 2 || d.Title == "" || len(criteria.values) == 0 {
		return a.draftUsage("")
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "description" {
			d.Description = desc
		}
	})
	id, err := a.draftIntakeArg(fs.Arg(0))
	if err != nil {
		return nil, err
	}
	d.Criteria, d.NotDependsOn = criteria.values, unlink.values
	return decideEach(id, fs.Args()[1:], d, api.CreateOptions{By: d.By}), nil
}

// decideEach makes one decision on each named draft, in order. When no
// draft waits afterwards, the last decision created the tickets, so it
// reports the whole creation as approve does: every created and held
// ticket, failing on a held one, and the plan command.
func decideEach(id int64, names []string, d api.DraftDecision, o api.CreateOptions) apiCall {
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		for _, name := range names {
			got, err := c.DecideDraft(ctx, id, name, d)
			if err != nil {
				return err //nolint:wrapcheck // the client's errors name the call
			}
			if err := say(w, "%s\n", decisionLine(d, got)); err != nil {
				return err
			}
		}
		ds, err := c.IntakeDrafts(ctx, id)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if slices.ContainsFunc(ds, func(d api.Draft) bool { return d.State == api.DraftWaiting }) {
			return nil
		}
		// Creation is idempotent: this reads the result, and retries any
		// draft the last decision's creation did not reach.
		res, err := c.CreateIntakeTickets(ctx, id, o)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return printCreated(w, res)
	}
}

func decisionLine(d api.DraftDecision, got api.Draft) string {
	line := fmt.Sprintf("%s %s", got.ID, got.State)
	if d.Action == api.DraftEdit {
		line += ": " + got.Summary
	}
	if got.Ticket != "" {
		line += " as " + got.Ticket
	}
	if got.Problem != "" {
		line += ": " + got.Problem
	}
	return line
}

// printCreated says what reached the tracker, what was held for a person
// and how to plan it. A held ticket fails the command, so it is never
// passed over.
func printCreated(w io.Writer, r api.CreateResult) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Created %d tickets under %s:\n", len(r.Created), r.Epic)
	var dropped []string
	for _, d := range r.Drafts {
		switch {
		case d.State == api.DraftDropped:
			dropped = append(dropped, d.ID)
		case d.Ticket != "" && d.State != api.DraftHeld:
			fmt.Fprintf(&b, "  %s  %s\n", d.Ticket, d.Summary)
		}
	}
	if len(dropped) > 0 {
		fmt.Fprintf(&b, "Dropped: %s\n", strings.Join(dropped, ", "))
	}
	if len(r.Held) > 0 {
		b.WriteString("Held for a person, their read-back failed:\n")
		for _, d := range r.Held {
			fmt.Fprintf(&b, "  %s (%s)  %s\n", d.Ticket, d.ID, d.Problem)
		}
	}
	for _, why := range r.Unassigned {
		b.WriteString(why + "\n")
	}
	fmt.Fprintf(&b, "Plan them with: %s\n", r.Plan)
	if err := say(w, "%s", b.String()); err != nil {
		return err
	}
	if n := len(r.Held); n > 0 {
		return fmt.Errorf("%d ticket held: fix it in the tracker before planning", n)
	}
	return nil
}
