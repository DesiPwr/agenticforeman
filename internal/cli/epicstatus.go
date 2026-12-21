package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// epicStatus prints what afm does on an epic now and what comes next, the
// lines Home and the epic's page show, from the API: its stage, Now, Next,
// the error afm hit, and the latest steps of its run building.
func epicStatus(ctx context.Context, c *api.Client, epic string, w io.Writer) error {
	e, err := c.Epic(ctx, epic)
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call
	}
	return say(w, "%s\n", strings.Join(activityLines(e.Epic, e.Stage, e.Activity), "\n"))
}

// activityLines lay out an epic's activity for a terminal.
func activityLines(epic, stage string, a api.Activity) []string {
	lines := []string{
		fmt.Sprintf("%s: %s", epic, stage),
		"Now: " + a.Now.Text + sinceClock(a.Now.Since),
		"Next: " + a.Next.Text,
	}
	if p := a.Problem; p != nil {
		at := ""
		if p.At != nil {
			at = " at " + clock(*p.At)
		}
		lines = append(lines, fmt.Sprintf("Problem%s: %s. %s", at, p.Text, p.Then))
	}
	if len(a.Feed) > 0 {
		lines = append(lines, "Latest steps:")
		for _, s := range a.Feed {
			lines = append(lines, fmt.Sprintf("  %s  %s  %s  %s", clock(s.At), s.Ticket, s.Agent, s.Text))
		}
	}
	return lines
}

func sinceClock(t *time.Time) string {
	if t == nil {
		return ""
	}
	return ", since " + clock(*t)
}

// clock is t's time of day on this machine's clock.
func clock(t time.Time) string { return t.Local().Format("15:04") }
