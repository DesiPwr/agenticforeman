package cli

import (
	"bytes"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// afm merge names a producer its merge order skipped, and why, under its
// Merged line; with none skipped it prints what it always has.
func TestMergedNamesTheProducersItSkipped(t *testing.T) {
	t.Parallel()
	const head = "Merged DEV-2: u as c. The run moves the ticket when it next polls.\n"
	skip := "merged without waiting for DEV-1 (produces api): DEV-2 joined the run after DEV-1 started building, and its CI passed on main's tip without DEV-1's code"
	tests := []struct {
		name    string
		skipped []string
		want    string
	}{
		{name: "none skipped", want: head},
		{name: "one skipped", skipped: []string{skip}, want: head + "  " + skip + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var w bytes.Buffer
			if err := merged(&w, api.MergeResult{Ticket: "DEV-2", URL: "u", Commit: "c", Skipped: tt.skipped}); err != nil {
				t.Fatal(err)
			}
			if w.String() != tt.want {
				t.Errorf("merged wrote %q, want %q", w.String(), tt.want)
			}
		})
	}
}
