package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// parseIntakeDismiss reads `afm intake dismiss <change-id> --epic <key>
// --reason <why>` and its --all form, which closes changes a new version
// proposed without applying them.
func (a App) parseIntakeDismiss(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm intake dismiss", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.Usage = func() { fmt.Fprintln(a.Stderr, intakeUsage); fs.PrintDefaults() }
	epic := fs.String("epic", "", "the epic whose change it is (required)")
	reason := fs.String("reason", "", "why it is dismissed (required)")
	all := fs.Bool("all", false, "dismiss every change of the epic still waiting")
	// interspersed takes each flag's next word as its value, so the one
	// flag with none goes in front of the rest.
	rest := slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--all" || s == "-all" })
	if len(rest) < len(args) {
		rest = append([]string{"--all"}, interspersed(rest)...)
	} else {
		rest = interspersed(rest)
	}
	if err := fs.Parse(rest); err != nil {
		return nil, errUsage
	}
	if *epic == "" || strings.TrimSpace(*reason) == "" || *all == (fs.NArg() == 1) || fs.NArg() > 1 {
		fs.Usage()
		return nil, errUsage
	}
	by := a.getenv("USER")
	if *all {
		return func(ctx context.Context, c *api.Client, w io.Writer) error {
			d, err := c.DismissEpicChanges(ctx, *epic, by, *reason)
			if err != nil {
				return err //nolint:wrapcheck // the client's errors name the call
			}
			return writeDismissed(w, d)
		}, nil
	}
	id, ok := a.intakeID(fs.Args(), "afm intake dismiss", "a change id")
	if !ok {
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		d, err := c.DismissEpicChange(ctx, *epic, id, by, *reason)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return writeDismissed(w, d)
	}, nil
}

func writeDismissed(w io.Writer, d api.EpicDismissal) error {
	switch len(d.Dismissed) {
	case 0:
		return say(w, "%s has no changes waiting.\n", d.Epic)
	case 1:
		return say(w, "Dismissed change %d of %s; nothing was written to the tracker.\n", d.Dismissed[0], d.Epic)
	}
	ids := make([]string, len(d.Dismissed))
	for i, id := range d.Dismissed {
		ids[i] = strconv.FormatInt(id, 10)
	}
	return say(w, "Dismissed %d changes of %s (%s); nothing was written to the tracker.\n", len(d.Dismissed), d.Epic, strings.Join(ids, ", "))
}
