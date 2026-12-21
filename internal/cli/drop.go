package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// parseDrop reads `afm drop <key> "<reason>"`: take a queued, held or
// stalled ticket out of a running run by hand, which moves it
// back to the tracker's ready state. With no --run, the run is
// the running one where the ticket is queued, held or stalled, else the
// newest one with it. Who asks is $USER, or operator.
func (a App) parseDrop(args []string) (apiCall, error) {
	fs, run := a.flags("drop")
	if err := fs.Parse(interspersed(args)); err != nil {
		return nil, errUsage
	}
	if fs.NArg() != 2 || strings.TrimSpace(fs.Arg(1)) == "" {
		fmt.Fprintln(a.Stderr, `afm drop: usage: afm drop <ticket> "<reason>" [--run <id>]`)
		return nil, errUsage
	}
	ref, err := api.ParseRunRef(*run)
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm drop: %v\n", err)
		return nil, errUsage
	}
	o := api.DropOptions{Reason: fs.Arg(1), By: cmp.Or(a.getenv("USER"), "operator")}
	key := fs.Arg(0)
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		res, err := c.DropTicket(ctx, ref, key, o)
		if err != nil {
			return err //nolint:wrapcheck // the server's error says why, such as a ticket building
		}
		if res.PR != 0 {
			return say(w, "Not dropping %s from run %d yet: %s has pull request #%d open, so the run asks in the inbox at its next poll. The tracker is not changed.\n",
				res.Ticket, res.RunID, res.Ticket, res.PR)
		}
		return say(w, "Dropping %s from run %d: it was %s; the run takes it out at its next poll. The tracker is not changed.\n", res.Ticket, res.RunID, res.Was)
	}, nil
}
