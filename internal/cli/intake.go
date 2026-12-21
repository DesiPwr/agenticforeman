package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
)

const intakeUsage = `Usage: afm intake <doc> --epic <key> [--version <v>] [--name <name>] [--format markdown] [--delta-from <v>]
       afm intake show <id> [--ledger]
       afm intake list
       afm intake draft <id> [--repo <dir>] [--pack <dir>]
       afm intake status <id> [--follow]
       afm intake carry <clause-id> <ticket> [--remove]
       afm intake mark <clause-id> nothing|deferred --reason <why>
       afm intake proposals <id>
       afm intake approve <proposal-id> [--ticket <key>]
       afm intake dismiss <proposal-id> | --all  --epic <key> --reason <why>
       afm intake drafts <id> [approve|drop|edit|create ...] (afm intake drafts -h)
       afm intake follow <path> --epic <key> --repo <dir> [--name <name>]
       afm intake following`

// parseIntake reads `afm intake <doc>`, `afm intake show <id>` and
// `afm intake list`. The document is read here, on the caller's machine,
// and its text sent, so the server need not see the caller's files.
func (a App) parseIntake(args []string) (apiCall, error) {
	if len(args) > 0 {
		switch args[0] {
		case "show":
			return a.parseIntakeShow(args[1:])
		case "list":
			return a.parseIntakeList(args[1:])
		case "draft":
			return a.parseIntakeDraft(args[1:])
		case "status":
			return a.parseIntakeStatus(args[1:])
		case "carry":
			return a.parseIntakeCarry(args[1:])
		case "mark":
			return a.parseIntakeMark(args[1:])
		case "proposals":
			return a.parseIntakeProposals(args[1:])
		case "approve":
			return a.parseIntakeApprove(args[1:])
		case "dismiss":
			return a.parseIntakeDismiss(args[1:])
		case "drafts":
			return a.parseDrafts(args[1:])
		case "follow":
			return a.parseIntakeFollow(args[1:])
		case "following":
			return a.parseIntakeFollowing(args[1:])
		}
	}
	fs := flag.NewFlagSet("afm intake", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.Usage = func() { fmt.Fprintln(a.Stderr, intakeUsage); fs.PrintDefaults() }
	var r api.IntakeRequest
	fs.StringVar(&r.Epic, "epic", "", "the epic the document is for (required)")
	fs.StringVar(&r.Version, "version", "", "the document's version, when it does not state one")
	fs.StringVar(&r.Name, "name", "", "the document's name in clause ids (default: from the file name)")
	fs.StringVar(&r.Format, "format", "", "the document's format (default: from the file's extension)")
	fs.StringVar(&r.DeltaFrom, "delta-from", "", "the kept version to compare with; only changed clauses are drafted")
	if err := fs.Parse(interspersed(args)); err != nil {
		return nil, errUsage
	}
	if fs.NArg() != 1 || r.Epic == "" {
		fs.Usage()
		return nil, errUsage
	}
	path := fs.Arg(0)
	r.Name, r.Format = cmp.Or(r.Name, intake.NameOf(path)), cmp.Or(r.Format, intake.FormatOf(path))
	if r.Format == "" {
		fmt.Fprintf(a.Stderr, "afm intake: %s has no extension; give its format with --format\n", path)
		return nil, errUsage
	}
	r.By = a.getenv("USER")
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		text, err := os.ReadFile(path) //nolint:gosec // the operator names the file to read
		if err != nil {
			return fmt.Errorf("read the document: %w", err)
		}
		r.Text = string(text)
		d, err := c.Intake(ctx, r)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if d.Delta != nil {
			return writeDelta(w, d)
		}
		return say(w, "Took in %s v%s for %s as intake %d: %d clauses.\nSee them with afm intake show %d.\n",
			d.Name, d.Version, d.Epic, d.ID, d.Clauses, d.ID)
	}, nil
}

func (a App) parseIntakeShow(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm intake show", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.Usage = func() { fmt.Fprintln(a.Stderr, intakeUsage); fs.PrintDefaults() }
	ledger := fs.Bool("ledger", false, "show the clause ledger: what carries each clause, and what holds the intake back")
	if err := fs.Parse(interspersed(args)); err != nil {
		return nil, errUsage
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return nil, errUsage
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		fmt.Fprintf(a.Stderr, "afm intake show: %q is not an intake id\n", fs.Arg(0))
		return nil, errUsage
	}
	if *ledger {
		return func(ctx context.Context, c *api.Client, w io.Writer) error { return showLedger(ctx, c, w, id) }, nil
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		cs, err := c.IntakeClauses(ctx, id)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if len(cs) == 0 {
			return say(w, "No clauses.\n")
		}
		for _, cl := range cs {
			if err := say(w, "%s  %s%s\n", cl.ID, wording(cl), carriedBy(cl.Ledger)); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

func (a App) parseIntakeList(args []string) (apiCall, error) {
	if len(args) != 0 {
		fmt.Fprintln(a.Stderr, intakeUsage)
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		ds, err := c.IntakeDocs(ctx)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if len(ds) == 0 {
			return say(w, "No documents taken in yet.\n")
		}
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tVERSION\tEPIC\tCLAUSES\tTAKEN IN")
		for _, d := range ds {
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%d\t%s\n", d.ID, d.Name, d.Version, d.Epic, d.Clauses, d.Created.Local().Format(time.DateTime))
		}
		if err := tw.Flush(); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		return nil
	}, nil
}
