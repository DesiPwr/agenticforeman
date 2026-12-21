package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
)

// parseIntakeDraft reads `afm intake draft <id> [--repo <dir>]`: review the
// document, then draft its tickets and ledger, in the repo given or else
// the one the intake recorded.
func (a App) parseIntakeDraft(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm intake draft", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.Usage = func() { fmt.Fprintln(a.Stderr, intakeUsage); fs.PrintDefaults() }
	var r api.IntakeDraftRequest
	fs.StringVar(&r.Repo, "repo", "", "the folder on this machine the tickets are for, which review reads (default: the one the intake recorded)")
	fs.StringVar(&r.Pack, "pack", "", "a pack whose [intake] skills to use (default: the server's)")
	if err := fs.Parse(interspersed(args)); err != nil {
		return nil, errUsage
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return nil, errUsage
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		fmt.Fprintf(a.Stderr, "afm intake draft: %q is not an intake id\n", fs.Arg(0))
		return nil, errUsage
	}
	// The server may run from another directory, so paths go absolute.
	for _, p := range []*string{&r.Repo, &r.Pack} {
		if *p == "" {
			continue
		}
		if *p, err = filepath.Abs(*p); err != nil {
			return nil, fmt.Errorf("afm intake draft: %w", err)
		}
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		d, err := c.IntakeDraft(ctx, id, r)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return say(w, "%s", draftText(d))
	}, nil
}

// draftText says the work started and how to follow it, or shows the
// questions for people, the drafted tickets and how the ledger marks the
// clauses.
func draftText(d api.IntakeDraft) string {
	if d.Started != "" {
		return fmt.Sprintf("Intake %d is %s on the server; closing this terminal does not stop it.\n"+
			"Follow it with afm intake status %d --follow.\n", d.ID, d.Started, d.ID)
	}
	if d.Waiting {
		return waitingText(d)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Intake %d: %d answered by lookup, %d questions for people, %d tickets.\n",
		d.ID, len(d.Questions.Answered), len(d.Questions.Questions), len(d.Drafts.Tickets))
	for _, q := range d.Questions.Questions {
		fmt.Fprintf(&b, "  %s (%s) %s Recommended: %s\n", q.ID, q.Owner, q.Question, q.Options[q.Recommended-1])
	}
	for _, t := range d.Drafts.Tickets {
		fmt.Fprintf(&b, "  %s [%s, %s, %s] %s\n", t.ID, t.Kind, t.Repo, t.Size, t.Title)
	}
	count := map[string]int{}
	for _, e := range d.Ledger.Clauses {
		count[e.Status]++
	}
	fmt.Fprintf(&b, "Ledger: %d carried, %d nothing to build, %d deferred, %d uncarried.\n",
		count[intake.Carried], count[intake.NothingToBuild], count[intake.Deferred], len(d.Uncarried))
	if n := len(d.Uncarried); n > 0 {
		fmt.Fprintf(&b, "Intake %d cannot move on while %d %s uncarried: %s. See afm intake show %d --ledger.\n",
			d.ID, n, plural(n, "clause is", "clauses are"), strings.Join(d.Uncarried, ", "), d.ID)
	}
	fmt.Fprintf(&b, "Files are in %s.\n", d.Dir)
	return b.String()
}

// waitingText says drafting waits, and for which open questions and whom.
func waitingText(d api.IntakeDraft) string {
	var b strings.Builder
	var open []api.PersonDecision
	for _, q := range d.Decisions {
		if q.State == "open" {
			open = append(open, q)
		}
	}
	fmt.Fprintf(&b, "Intake %d is reviewed; drafting waits for %d %s, in the decisions inbox:\n",
		d.ID, len(open), plural(len(open), "answer", "answers"))
	for _, q := range open {
		fmt.Fprintf(&b, "  decision %d (%s) %s\n", q.ID, q.Owner, q.Question)
	}
	fmt.Fprintf(&b, "Answer with afm decide <id> <option>, follow with afm intake status %d, then run afm intake draft %d again.\n", d.ID, d.ID)
	return b.String()
}
