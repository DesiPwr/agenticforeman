package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// parseDecide reads `afm decide <id> <option> [note]`: the option by its
// number or its text, and the rest of the line as the note. Who answers is
// $USER, or operator. Decisions are numbered across runs, so it takes no
// --run.
func (a App) parseDecide(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm decide", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	if err := fs.Parse(args); err != nil {
		return nil, errUsage
	}
	switch fs.Arg(0) {
	case "ask":
		return a.parseAsk(fs.Args()[1:])
	case "applied":
		return a.parseApplied(fs.Args()[1:])
	}
	if fs.NArg() < 2 {
		fmt.Fprintln(a.Stderr, `afm decide: usage: afm decide <decision id> <option> ["<note>"]`)
		return nil, errUsage
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		fmt.Fprintf(a.Stderr, "afm decide: %q is not a decision id; afm inbox lists them\n", fs.Arg(0))
		return nil, errUsage
	}
	o := api.AnswerOptions{Option: fs.Arg(1), Note: strings.Join(fs.Args()[2:], " "), By: cmp.Or(a.getenv("USER"), "operator")}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		d, err := c.AnswerDecision(ctx, id, o)
		if err != nil {
			return err //nolint:wrapcheck // the server's error says why, such as an answer already given
		}
		return sayDecided(w, d)
	}, nil
}

// parseAsk reads `afm decide ask <id> ["<one-line question>?"]`: file the
// decision as a question ticket in the pack's tracker, so its owner answers
// it there, titled with the one-line question, which a decision whose asker
// wrote none needs. Asking one already asked names its ticket and files
// none.
func (a App) parseAsk(args []string) (apiCall, error) {
	if len(args) < 1 {
		fmt.Fprintln(a.Stderr, `afm decide: usage: afm decide ask <decision id> ["<the question in one line>?"]`)
		return nil, errUsage
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id <= 0 {
		fmt.Fprintf(a.Stderr, "afm decide ask: %q is not a decision id; afm inbox lists them\n", args[0])
		return nil, errUsage
	}
	o := api.AskOptions{Title: strings.Join(args[1:], " ")}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		d, err := c.AskDecision(ctx, id, o)
		if err != nil {
			return err //nolint:wrapcheck // the server's error says why, such as a tracker that cannot file questions
		}
		return say(w, "%s\n", d.Asked)
	}, nil
}

// parseApplied reads `afm decide applied <id> [note]`: mark an answered
// decision applied, for an answer a person already carried out by hand, so
// afm never applies it. Who marks it is $USER, or operator.
func (a App) parseApplied(args []string) (apiCall, error) {
	if len(args) < 1 {
		fmt.Fprintln(a.Stderr, `afm decide: usage: afm decide applied <decision id> ["<what you did>"]`)
		return nil, errUsage
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id <= 0 {
		fmt.Fprintf(a.Stderr, "afm decide applied: %q is not a decision id; afm inbox lists them\n", args[0])
		return nil, errUsage
	}
	o := api.AppliedOptions{Note: strings.Join(args[1:], " "), By: cmp.Or(a.getenv("USER"), "operator")}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		d, err := c.MarkDecisionApplied(ctx, id, o)
		if err != nil {
			return err //nolint:wrapcheck // the server's error says why, such as a decision still open
		}
		return say(w, "Decision %d is marked applied by %s; afm will not apply it.\n", d.ID, d.AppliedBy)
	}, nil
}

// sayDecided says what an answer chose and what happens next.
func sayDecided(w io.Writer, d api.PersonDecision) error {
	chosen := ""
	if d.Answer >= 1 && d.Answer <= len(d.Options) {
		chosen = ", " + d.Options[d.Answer-1]
	}
	applies := ""
	if d.Applies != "" {
		applies = " " + d.Applies
	}
	// An intake's question holds no tickets: drafting waits for it.
	if d.IntakeID != 0 {
		if d.TrackerKey != "" {
			applies += fmt.Sprintf(" It is also asked in %s; afm leaves that ticket as it is.", trackerRef(d))
		}
		return say(w, "Decision %d answered: option %d%s.%s\n", d.ID, d.Answer, chosen, applies)
	}
	return say(w, "Decision %d answered: option %d%s. The %s is told, and tickets held for it can start.%s\n",
		d.ID, d.Answer, chosen, cmp.Or(d.Asker, "asker"), applies)
}

// trackerRef is a decision's tracker ticket with its link, when afm has it.
func trackerRef(d api.PersonDecision) string {
	if d.TrackerURL == "" {
		return d.TrackerKey
	}
	return fmt.Sprintf("%s (%s)", d.TrackerKey, d.TrackerURL)
}
