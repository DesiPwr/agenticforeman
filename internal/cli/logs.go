package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// parseLogs reads `afm logs`: a run's log lines, a ticket's agent sessions
// (--ticket), or what one session said and did (--session). Pages are read
// until there are no more.
func (a App) parseLogs(args []string) (apiCall, error) {
	fs, run := a.flags("logs")
	ticket := fs.String("ticket", "", "list this ticket's agent sessions instead")
	session := fs.String("session", "", "show what this agent session wrote and called instead")
	after := fs.Int64("after", 0, "start after this line or output ID")
	limit := fs.Int("limit", api.DefaultPageLimit, fmt.Sprintf("lines or items to read per call, up to %d", api.MaxPageLimit))
	ref, _, err := a.parse(fs, run, args, 0, "no arguments")
	if err != nil {
		return nil, err
	}
	switch {
	case *ticket != "" && *session != "":
		fmt.Fprintln(a.Stderr, "afm logs: give --ticket or --session, not both")
		return nil, errUsage
	case *limit < 1 || *limit > api.MaxPageLimit || *after < 0:
		fmt.Fprintf(a.Stderr, "afm logs: --limit must be from 1 to %d and --after not negative\n", api.MaxPageLimit)
		return nil, errUsage
	}
	page := api.Page{After: *after, Limit: *limit}
	switch {
	case *ticket != "":
		return func(ctx context.Context, c *api.Client, w io.Writer) error { return agents(ctx, c, ref, *ticket, w) }, nil
	case *session != "":
		return func(ctx context.Context, c *api.Client, w io.Writer) error { return output(ctx, c, *session, page, w) }, nil
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error { return runLog(ctx, c, ref, page, w) }, nil
}

func runLog(ctx context.Context, c *api.Client, ref api.RunRef, p api.Page, w io.Writer) error {
	printed := 0
	for {
		lp, err := c.RunLog(ctx, ref, p, api.LogFilter{})
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		for _, l := range lp.Lines {
			var attrs []string
			for _, k := range slices.Sorted(maps.Keys(l.Attrs)) {
				attrs = append(attrs, k+"="+l.Attrs[k])
			}
			if err := say(w, "%s  %s  %s  %s\n", l.Time.Local().Format(time.TimeOnly), l.Level, l.Message, strings.Join(attrs, " ")); err != nil {
				return err
			}
			printed++
		}
		if !lp.More {
			break
		}
		p.After = lp.Next
	}
	if printed == 0 {
		return say(w, "No log lines.\n")
	}
	return nil
}

func agents(ctx context.Context, c *api.Client, ref api.RunRef, key string, w io.Writer) error {
	as, err := c.TicketAgents(ctx, ref, key)
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call
	}
	if len(as) == 0 {
		return say(w, "No agent sessions.\n")
	}
	for _, s := range as {
		took := s.EndedAt.Sub(s.StartedAt).Round(time.Second)
		// Said outright, so a long session is not read as one still running.
		state := "ended"
		if s.Running {
			state = "running"
		}
		if err := say(w, "%s  %s  %s  %d turns  $%.2f  started %s, %s\n", s.Session, s.Role, state, s.Turns, s.Usage.CostUSD,
			s.StartedAt.Local().Format(time.DateTime), took); err != nil {
			return err
		}
	}
	return nil
}

func output(ctx context.Context, c *api.Client, session string, p api.Page, w io.Writer) error {
	for {
		op, err := c.AgentOutput(ctx, session, p)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		for _, it := range op.Items {
			line := it.Text
			if it.Kind == "tool_use" {
				line = it.Tool + " " + string(it.Input)
			}
			if err := say(w, "#%d %s  %s\n", it.ID, it.Kind, line); err != nil {
				return err
			}
		}
		if !op.More {
			return nil
		}
		p.After = op.Next
	}
}
