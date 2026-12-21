package cli

import (
	"context"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/resources"
)

// parseTop reads `afm top`: the run's latest resource sample, as the server
// sorted it, heaviest memory first.
func (a App) parseTop(args []string) (apiCall, error) {
	fs, run := a.flags("top")
	ref, _, err := a.parse(fs, run, args, 0, "no arguments")
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		s, err := c.Resources(ctx, ref)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return writeTop(w, s, a.now())
	}, nil
}

func writeTop(w io.Writer, s api.Sample, now time.Time) error {
	if err := writeGitHub(w, s.GitHub, now); err != nil {
		return err
	}
	if s.At.IsZero() {
		// A run with no sample yet, or a server with no run: plan usage alone.
		if err := writePlanUsage(w, s.Plan, now); err != nil {
			return err
		}
		return say(w, "No resource sample yet; a run takes its first once it starts building.\n")
	}
	m := s.Machine
	if err := say(w, "Run %d at %s: machine %d CPUs, %.0f%% CPU, %s of %s\n\n", s.RunID, s.At.Local().Format(time.TimeOnly),
		m.CPUs, m.CPUPercent, resources.FormatBytes(m.MemoryBytes), resources.FormatBytes(m.MemoryTotalBytes)); err != nil {
		return err
	}
	if line := DiskLine(m.Disk); line != "" {
		if err := say(w, "%s\n\n", line); err != nil {
			return err
		}
	}
	if err := writePlanUsage(w, s.Plan, now); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TICKET\tMEMORY\tCPU\tAGENTS\tSTACK\tPROJECT")
	for _, t := range s.Tickets {
		fmt.Fprintf(tw, "%s\t%s\t%.0f%%\t%s\t%s\t%s\n", t.Ticket, resources.FormatBytes(t.MemoryBytes), t.CPUPercent,
			resources.FormatBytes(t.Agents.MemoryBytes), resources.FormatBytes(t.Stack.MemoryBytes), dash(t.Project))
	}
	fmt.Fprintln(tw, "\t\t\t\t\t")
	fmt.Fprintln(tw, "AGENT\tMEMORY\tCPU\tTICKET\tGROUP\t")
	for _, ag := range s.Agents {
		fmt.Fprintf(tw, "%s\t%s\t%.0f%%\t%s\tpgid %d\t\n", ag.Agent, resources.FormatBytes(ag.MemoryBytes), ag.CPUPercent,
			dash(ag.Ticket), ag.PGID)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

// DiskLine says how much disk is free on the host and in Docker, or "" with
// no reading.
func DiskLine(d *disk.Space) string {
	if d == nil {
		return ""
	}
	docker := "Docker not read"
	if d.Docker {
		docker = disk.FormatGB(d.DockerFree) + " free in Docker"
	}
	return fmt.Sprintf("Disk: %s free on the host, %s", disk.FormatGB(d.HostFree), docker)
}

// writeGitHub says how many GitHub calls the server made in the last hour
// and how much of the REST allowance is left. An older server sends none.
func writeGitHub(w io.Writer, u *github.Usage, now time.Time) error {
	if u == nil {
		return nil
	}
	if err := say(w, "GitHub in the last hour: %d REST calls (%d more answered 304 Not Modified, %d answered from afm's cache), %d GraphQL.\n",
		u.REST, u.NotModified, u.Cached, u.GraphQL); err != nil {
		return err
	}
	switch {
	case u.Limit == 0:
		return say(w, "GitHub allowance: not reported yet.\n\n")
	case u.Low:
		return say(w, "GitHub allowance: %d of %d REST calls left, resets in %s, at %s. Low: afm polls slowly until then.\n\n",
			u.Remaining, u.Limit, span(u.Reset.Sub(now)), u.Reset.Local().Format(time.TimeOnly))
	}
	return say(w, "GitHub allowance: %d of %d REST calls left, resets in %s, at %s.\n\n",
		u.Remaining, u.Limit, span(u.Reset.Sub(now)), u.Reset.Local().Format(time.TimeOnly))
}

// writePlanUsage lists each plan window with the time left until it resets.
// A window afm has no figure for says so: 0% would read as a fresh window.
func writePlanUsage(w io.Writer, p *api.PlanUsage, now time.Time) error {
	switch {
	case p == nil:
		return say(w, "Plan usage: no figure yet; the CLI reports it during an agent's turn.\n\n")
	case p.Reading:
		return say(w, "Plan usage: being read%s.\n\n", failedNote(p))
	case !p.At.IsZero():
		// The server's own read, which a newer server always gives.
		if err := say(w, "Plan usage: %.0f%% of the week, read %s ago%s.\n\n", p.Weekly*100, span(now.Sub(p.At)), failedNote(p)); err != nil {
			return err
		}
		if len(p.Windows) == 0 {
			return nil
		}
	case len(p.Windows) == 0:
		// The /usage probe reads the week's figure before any turn reports
		// windows.
		return say(w, "Plan usage: %.0f%% of the week, from the /usage probe; no window figures yet.\n\n", p.Weekly*100)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PLAN\tMODEL\tUSED\tRESETS")
	for _, pw := range p.Windows {
		resets := pw.ResetsAt.Local().Format("Mon 15:04")
		if pw.Used == nil {
			fmt.Fprintf(tw, "%s\t%s\tno figure\treset %s ago, at %s\n", pw.Name, pw.Model, span(now.Sub(pw.ResetsAt)), resets)
			continue
		}
		fmt.Fprintf(tw, "%s\t%s\t%.0f%%\tin %s, at %s\n", pw.Name, pw.Model, *pw.Used*100, span(pw.ResetsAt.Sub(now)), resets)
	}
	fmt.Fprintln(tw)
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

// failedNote says why the server's latest read of plan usage failed, if it
// did.
func failedNote(p *api.PlanUsage) string {
	if p.Failed == "" {
		return ""
	}
	return "; the latest read failed: " + p.Failed
}

// span is a duration in its two largest units: 2d 4h, 3h 10m, 45m.
func span(d time.Duration) string {
	d = d.Round(time.Minute)
	days, hours, mins := int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour), int(d%time.Hour/time.Minute)
	switch {
	case d < time.Minute:
		return "under a minute"
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, mins)
	}
	return fmt.Sprintf("%dm", mins)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
