package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// timingSteps are the step columns of afm worker timings, in build order,
// as the store names them.
var timingSteps = []string{"start", "stack", "build", "checks", "review", "pr"}

// parseTimings reads afm worker timings [machine] [--json]: every
// ticket's step times, or one machine's with its speed per repo against
// the conductor.
func (a App) parseTimings(args []string) (apiCall, error) {
	var machine string
	asJSON := false
	for _, arg := range args {
		switch {
		case arg == "--json" || arg == "-json":
			asJSON = true
		case strings.HasPrefix(arg, "-") || machine != "":
			fmt.Fprintln(a.Stderr, "afm worker timings: usage: afm worker timings [machine] [--json]")
			return nil, errUsage
		default:
			machine = arg
		}
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		t, err := c.WorkerTimings(ctx, machine)
		if err != nil {
			return err //nolint:wrapcheck // the server says why
		}
		if asJSON {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			if err := enc.Encode(t); err != nil {
				return fmt.Errorf("write: %w", err)
			}
			return nil
		}
		return writeTimings(w, t)
	}, nil
}

func writeTimings(w io.Writer, t api.WorkerTimings) error {
	if len(t.Tickets) == 0 {
		return say(w, "No ticket's steps are timed yet%s.\n", onMachine(t.Machine))
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TICKET\tRUN\tMACHINE\tREPO\tSTART\tSTACK\tBUILD\tCHECKS\tREVIEW\tPR\tTOTAL\tSTATE")
	for _, tt := range t.Tickets {
		cells := []string{tt.Ticket, fmt.Sprint(tt.Run), tt.Machine, tt.Repo}
		for _, name := range timingSteps {
			cells = append(cells, stepCell(tt.Steps, name))
		}
		state := "running"
		switch {
		case tt.Done:
			state = "done"
		case len(tt.Steps) > 0 && tt.Steps[len(tt.Steps)-1].EndedAt != nil:
			state = "stopped"
		}
		cells = append(cells, seconds(tt.Seconds), state)
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	for _, sp := range t.Speed {
		if err := say(w, "%s\n", sp.Says); err != nil {
			return err
		}
	}
	return nil
}

// stepCell is how long the named step took; "-" when the build has not
// reached it.
func stepCell(steps []api.StepTime, name string) string {
	for _, st := range steps {
		if st.Step == name {
			return seconds(st.Seconds)
		}
	}
	return "-"
}

func seconds(s float64) string {
	return (time.Duration(s) * time.Second).Round(time.Second).String()
}

func onMachine(m string) string {
	if m == "" {
		return ""
	}
	return " on " + m
}
