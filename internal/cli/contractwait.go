package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

const contractWaitUsage = `afm plan contract-wait: usage: afm plan contract-wait --release <ticket> <writer> --why "<text>" [--run <id>]`

// parsePlanContractWait reads `afm plan contract-wait --release <ticket>
// <writer> --why "<text>"`, an operator's release of ticket's wait on the
// contracts writer writes, recorded with the plan like an overlap
// class. Who releases it is $USER, or operator.
func (a App) parsePlanContractWait(args []string) (apiCall, error) {
	fs, run := a.flags("plan contract-wait")
	release := fs.Bool("release", false, "release the ticket's wait on the writer's contracts: it merges without waiting for the writer")
	why := fs.String("why", "", "why the wait is released, shown by afm status")
	// The two tickets follow --release, and flag stops at the first
	// argument that is not a flag, so they are taken off and the rest read.
	var keys []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return nil, errUsage
		}
		args = fs.Args()
		if len(args) > 0 {
			keys, args = append(keys, args[0]), args[1:]
		}
	}
	ref, err := api.ParseRunRef(*run)
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm plan contract-wait: %v\n", err)
		return nil, errUsage
	}
	if !*release || len(keys) != 2 || strings.TrimSpace(*why) == "" {
		fmt.Fprintln(a.Stderr, contractWaitUsage)
		return nil, errUsage
	}
	o := api.ContractReleaseOptions{Ticket: keys[0], Writer: keys[1], Why: strings.TrimSpace(*why), By: cmp.Or(a.getenv("USER"), "operator")}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		res, err := c.ReleaseContractWait(ctx, ref, o)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return say(w, "Released %s's wait on %s in run %d; the run applies it at once.\n%s", o.Ticket, o.Writer, res.RunID, res.Text)
	}, nil
}
