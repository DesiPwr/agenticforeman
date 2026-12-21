package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// endStates are the ticket states afm timeline --follow stops at, each with
// the line it ends on. A closed pull request ends a ticket too, so following
// one never waits for a merge that cannot come.
var endStates = map[string]string{
	"done":    "merged",
	"held":    "is held",
	"stalled": "is stalled",
	"closed":  "is closed",
}

// roleNames are how the who column names each agent role.
var roleNames = map[string]string{"qa": "QA", "db": "DB agent"}

// parseTimeline reads `afm timeline <key> [--follow]`. It is a client of the
// timeline call alone, plus the ticket's own read to know when to stop
// following.
func (a App) parseTimeline(args []string) (apiCall, error) {
	fs, run := a.flags("timeline")
	follow := fs.Bool("follow", false, "keep printing new steps until the ticket is merged, held or stalled")
	every := fs.Duration("every", 5*time.Second, "with --follow, how often to look for new steps")
	// interspersed takes every flag to have a value, so the one flag that
	// has none goes first.
	var first, rest []string
	for _, arg := range args {
		if arg == "--follow" || arg == "-follow" {
			first = append(first, arg)
			continue
		}
		rest = append(rest, arg)
	}
	ref, keys, err := a.parse(fs, run, append(first, interspersed(rest)...), 1, "one ticket")
	if err != nil {
		return nil, err
	}
	if *every <= 0 {
		fmt.Fprintln(a.Stderr, "afm timeline: --every must be more than zero")
		return nil, errUsage
	}
	key := keys[0]
	if !*follow {
		return func(ctx context.Context, c *api.Client, w io.Writer) error {
			n, err := printSteps(ctx, c, ref, key, 0, w)
			if err == nil && n == 0 {
				return say(w, "No steps yet.\n")
			}
			return err
		}, nil
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		return followTimeline(ctx, c, ref, key, *every, w)
	}, nil
}

// followTimeline prints new steps every so often until the ticket reaches
// an end state, or ctx ends. The state is read before the steps, so every
// step made before the ticket ended is printed before afm says it ended.
func followTimeline(ctx context.Context, c *api.Client, ref api.RunRef, key string, every time.Duration, w io.Writer) error {
	printed := 0
	for {
		t, err := c.Ticket(ctx, ref, key)
		if err != nil {
			return unlessEnded(ctx, err)
		}
		n, err := printSteps(ctx, c, ref, key, printed, w)
		if err != nil {
			return unlessEnded(ctx, err)
		}
		printed = n
		if end, ok := endStates[t.State]; ok {
			return say(w, "%s %s.\n", key, end)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}

// unlessEnded is err, or nil once ctx has ended: an interrupt stops
// following cleanly, as afm watch does.
func unlessEnded(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil //nolint:nilerr // the call failed because the operator stopped following
	}
	return err
}

// printSteps prints the ticket's steps after the first skip, oldest first,
// and returns how many steps the ticket has.
func printSteps(ctx context.Context, c *api.Client, ref api.RunRef, key string, skip int, w io.Writer) (int, error) {
	got, err := c.TicketTimeline(ctx, ref, key)
	if err != nil {
		return 0, err //nolint:wrapcheck // the client's errors name the call
	}
	steps := slices.SortedStableFunc(slices.Values(got), func(x, y api.TimelineStep) int { return x.At.Compare(y.At) })
	for _, s := range steps[min(skip, len(steps)):] {
		if err := say(w, "%s  %s  %s\n", s.At.Local().Format(time.DateTime), who(s.Actor), s.Title); err != nil {
			return 0, err
		}
	}
	return len(steps), nil
}

// who names a step's actor: an agent by its role, afm as afm, a person by
// name.
func who(a api.Actor) string {
	switch a.Kind {
	case api.ActorAgent:
		if name, ok := roleNames[a.Role]; ok {
			return name
		}
		return cmp.Or(a.Role, a.Name, "an agent")
	case api.ActorPerson:
		if a.Name == "" {
			return "a person"
		}
		return a.Name
	}
	return "afm"
}
