package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

const overlapUsage = `afm plan overlap: usage: afm plan overlap <ticket> <ticket> --surface <s> --class additive|defining --why "<text>" [--run <id>]`

// parsePlanOverlap reads `afm plan overlap <ticket> <ticket> --surface <s>
// --class additive|defining --why "<text>"`, an operator's class of one
// overlap of a run's plan. A defining class names the first
// ticket the definer. Who classes it is $USER, or operator.
func (a App) parsePlanOverlap(args []string) (apiCall, error) {
	fs, run := a.flags("plan overlap")
	surface := fs.String("surface", "", "the surface the two tickets overlap on, as afm status names it")
	class := fs.String("class", "", "additive (neither waits for the other) or defining (the first ticket goes first)")
	why := fs.String("why", "", "why the overlap is classed so, shown by afm status")
	// The tickets come first, and flag stops at the first argument that is
	// not a flag, so they are taken off before the flags are read.
	var keys []string
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		keys, args = append(keys, args[0]), args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return nil, errUsage
	}
	keys = append(keys, fs.Args()...)
	ref, err := api.ParseRunRef(*run)
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm plan overlap: %v\n", err)
		return nil, errUsage
	}
	o := api.OverlapOptions{Tickets: keys, Surface: strings.TrimSpace(*surface), Class: *class, Why: strings.TrimSpace(*why),
		By: cmp.Or(a.getenv("USER"), "operator")}
	if len(keys) != 2 || o.Surface == "" || o.Why == "" || (o.Class != "additive" && o.Class != "defining") {
		fmt.Fprintln(a.Stderr, overlapUsage)
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		res, err := c.ClassOverlap(ctx, ref, o)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return say(w, "Classed the overlap in run %d; the run applies it at once.\n%s", res.RunID, res.Text)
	}, nil
}
