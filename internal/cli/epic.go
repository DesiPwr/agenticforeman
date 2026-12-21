package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

const epicUsage = `Usage: afm epic start <key> <prd> [--existing]

Starts an epic from its requirements document (a file in a git working copy),
which afm then follows: each new version is taken in as it is published.

  --existing  the epic's tickets exist already in the tracker: take the document
              in as their baseline without review or drafting, create nothing,
              and link each ticket to the clauses it carries`

func (a App) parseEpic(args []string) (apiCall, error) {
	if len(args) == 0 || args[0] != "start" {
		fmt.Fprintln(a.Stderr, epicUsage)
		return nil, errUsage
	}
	fs := flag.NewFlagSet("afm epic start", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.Usage = func() { fmt.Fprintln(a.Stderr, epicUsage) }
	var r api.EpicRequest
	fs.BoolVar(&r.Existing, "existing", false, "the epic's tickets exist already: take the document as their baseline")
	if err := fs.Parse(interspersed(args[1:])); err != nil {
		return nil, errUsage
	}
	if fs.NArg() != 2 {
		fs.Usage()
		return nil, errUsage
	}
	r.Epic = fs.Arg(0)
	var err error
	// The server reads the document itself, from where it lies.
	if r.Path, err = filepath.Abs(fs.Arg(1)); err != nil {
		return nil, fmt.Errorf("find the document: %w", err)
	}
	r.By = a.getenv("USER")
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		e, err := c.StartEpic(ctx, r)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return writeStartedEpic(w, e)
	}, nil
}

// writeStartedEpic says where a newly started epic stands.
func writeStartedEpic(w io.Writer, e api.Epic) error {
	from := fmt.Sprintf("%s v%s", e.Name, e.Latest)
	if e.Existing {
		from += fmt.Sprintf(" as the baseline of its %d %s", e.Created, plural(e.Created, "existing ticket", "existing tickets"))
	}
	lines := []string{fmt.Sprintf("Started %s from %s: %s.", e.Epic, from, e.Stage)}
	if n := len(e.Uncarried); n > 0 {
		lines = append(lines, fmt.Sprintf("%d %s no ticket carries: %s", n, plural(n, "clause", "clauses"), strings.Join(e.Uncarried, ", ")))
	}
	lines = append(lines, "afm serve follows its document from now on; see the epic's page in afm ui.")
	return say(w, "%s\n", strings.Join(lines, "\n"))
}
