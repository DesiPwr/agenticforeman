package scheduler

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestFormatStatus(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	now := start.Add(2*time.Hour + 5*time.Minute)
	run := store.Run{ID: 3, Epic: "AgenticForeman 0.1", StartedBy: "naresh", State: "running", StartedAt: start, Version: "v0.1.0"}
	tickets := []store.Ticket{
		{Key: "DEV-28", State: StateBuilding, Branch: "afm/dev-28-scheduler", StartedAt: start.Add(time.Hour), UpdatedAt: start.Add(time.Hour)},
		{Key: "DEV-29", State: StateDone, Branch: "afm/dev-29-release", PR: 9, StartedAt: start, PROpenedAt: start.Add(3 * time.Minute), UpdatedAt: start.Add(42 * time.Minute)},
		{Key: "DEV-30", State: StateHeld, StartedAt: start, UpdatedAt: start},
		// A pull request from an older store, which never recorded when it opened.
		{Key: "DEV-31", State: StateReview, Branch: "afm/dev-31-old", PR: 10, StartedAt: start, UpdatedAt: start},
		{Key: "DEV-32", State: StateQueued, Waits: "waits for DEV-28: they share the surface api (a conflict set)", StartedAt: start, UpdatedAt: start},
		// Resumed into run 9, which holds it now.
		{Key: "DEV-33", State: StateMoved, MovedTo: 9, Branch: "afm/dev-33", StartedAt: start, UpdatedAt: start.Add(9 * time.Minute)},
	}
	got := FormatStatus(run, tickets, now)
	for _, want := range []string{
		"Run 3: AgenticForeman 0.1, running, afm v0.1.0, started by naresh",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
	// Columns: key, state, branch, PR, time to pull request, elapsed.
	want := [][]string{
		{"KEY", "STATE", "BRANCH", "PR", "TO_PR", "ELAPSED"},
		{"DEV-28", "building", "afm/dev-28-scheduler", "-", "-", "1h05m"}, // still going: now minus start
		{"DEV-29", "done", "afm/dev-29-release", "#9", "3m", "42m"},       // finished: last update minus start
		{"DEV-30", "held", "-", "-", "-", "0m"},
		{"DEV-31", "review", "afm/dev-31-old", "#10", "-", "2h05m"},
		{"DEV-32", "queued", "-", "-", "-", "-"},                           // not started, so no time yet
		{"DEV-33", "moved", "to", "run", "9", "afm/dev-33", "-", "-", "-"}, // no time here: run 9 builds it
	}
	table, waiting, _ := strings.Cut(got, "\n\nWaiting:\n")
	var rows [][]string
	for _, l := range strings.Split(table, "\n")[2:] {
		if strings.TrimSpace(l) != "" {
			rows = append(rows, strings.Fields(l))
		}
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("status rows = %q, want %q:\n%s", rows, want, got)
	}
	if want := "  DEV-32  waits for DEV-28: they share the surface api (a conflict set)\n"; waiting != want {
		t.Errorf("waiting = %q, want %q:\n%s", waiting, want, got)
	}
}

// A ticket in review whose pull request is ready to merge reads as ready,
// its time still running to now; a ticket in any other state keeps its own
func TestFormatStatusReadyShowsAReadyPullRequestAsReady(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 11, 7, 0, 0, 0, time.UTC)
	now := start.Add(90 * time.Minute)
	tickets := []store.Ticket{
		{Key: "DEV-353", State: StateReview, PR: 341, StartedAt: start, UpdatedAt: start},
		{Key: "DEV-357", State: StateReview, PR: 342, StartedAt: start, UpdatedAt: start},
		{Key: "DEV-359", State: StateDone, PR: 343, StartedAt: start, UpdatedAt: start},
	}
	ready := map[string]bool{"DEV-353": true, "DEV-359": true}
	got := FormatStatusReady(store.Run{ID: 1}, tickets, ready, now)
	for key, want := range map[string]string{"DEV-353": "ready 1h30m", "DEV-357": "review 1h30m", "DEV-359": "done 0m"} {
		var row []string
		for _, l := range strings.Split(got, "\n") {
			if fs := strings.Fields(l); len(fs) > 0 && fs[0] == key {
				row = fs
			}
		}
		if len(row) < 6 || row[1]+" "+row[5] != want {
			t.Errorf("%s row = %q, want state and elapsed %q:\n%s", key, row, want, got)
		}
	}
}

func TestFormatElapsed(t *testing.T) {
	t.Parallel()
	tests := map[time.Duration]string{
		0:                            "0m",
		59 * time.Second:             "0m",
		42 * time.Minute:             "42m",
		time.Hour:                    "1h00m",
		26*time.Hour + 3*time.Minute: "26h03m",
		-5 * time.Minute:             "0m",
	}
	for d, want := range tests {
		if got := formatElapsed(d); got != want {
			t.Errorf("formatElapsed(%v) = %q, want %q", d, got, want)
		}
	}
}
