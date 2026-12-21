package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// parseRepair reads `afm repair release <repo> "<reason>"`: let a repo's
// tickets stop waiting for the fix of its red base, for a fix no ticket can
// make, while afm keeps the repair open until the base is green. Who
// releases is $USER, or operator.
func (a App) parseRepair(args []string) (apiCall, error) {
	const usage = `afm repair: usage: afm repair release <owner/name> "<reason>"`
	if len(args) != 3 || args[0] != "release" || !strings.Contains(args[1], "/") || strings.TrimSpace(args[2]) == "" {
		fmt.Fprintln(a.Stderr, usage)
		return nil, errUsage
	}
	o := api.RepairReleaseOptions{Repo: args[1], Reason: args[2], By: cmp.Or(a.getenv("USER"), "operator")}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		res, err := c.ReleaseRepair(ctx, o)
		if err != nil {
			return err //nolint:wrapcheck // the server's error says why, such as no repair under way
		}
		return say(w, "Released %s: its tickets no longer wait for the fix %s. %s stays red, and afm merges nothing into it until it is green.\n",
			res.Repo, res.Fix, res.Base)
	}, nil
}
