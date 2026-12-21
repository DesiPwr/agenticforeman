package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// parseFirst reads `afm first --run <run> <KEY>... [--clear]`: mark tickets
// already in a run first, so each takes the next free builder ahead of the
// rest of the run, or take the mark off. The run is named by its
// ID, never guessed, as a mark on the wrong run would quietly do nothing.
// Who asks is $USER, or operator.
func (a App) parseFirst(args []string) (apiCall, error) {
	fs, run := a.flags("first")
	clearMark := fs.Bool("clear", false, "take the first mark off the tickets")
	usage := func() (apiCall, error) {
		fmt.Fprintln(a.Stderr, "afm first: usage: afm first --run <id> <ticket>... [--clear]")
		return nil, errUsage
	}
	if err := fs.Parse(interspersed(args)); err != nil {
		return nil, errUsage
	}
	ref, err := api.ParseRunRef(*run)
	if err != nil || ref == api.Latest || fs.NArg() == 0 {
		return usage()
	}
	keys, err := api.CleanTickets(fs.Args())
	if err != nil {
		return usage()
	}
	o := api.FirstOptions{Tickets: keys, Clear: *clearMark, By: cmp.Or(a.getenv("USER"), "operator")}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		res, err := c.MarkFirst(ctx, ref, o)
		if err != nil {
			return err //nolint:wrapcheck // the server's error says why, such as a ticket not in the run
		}
		now := "none"
		if len(res.First) > 0 {
			now = strings.Join(res.First, ", ")
		}
		named := strings.Join(keys, ", ")
		if o.Clear {
			return say(w, "Cleared the first mark on %s in run %d. First now: %s.\n", named, res.RunID, now)
		}
		return say(w, "Marked %s first in run %d: each takes the next free builder ahead of the rest of the run. First now: %s.\n",
			named, res.RunID, now)
	}, nil
}
