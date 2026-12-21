package cli

import (
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// afm merge marks a pull request that fixes red main, so a person sees why
// it is offered while main is red.
func TestPRLineSaysWhichPullRequestFixesRedMain(t *testing.T) {
	tests := []struct {
		name  string
		fixes bool
		want  string
	}{
		{name: "an ordinary pull request", want: `o/r #4 "Fix login" (DEV-1)`},
		{name: "one that fixes red main", fixes: true, want: `o/r #4 "Fix login" (DEV-1), fixes red main: its CI passed where main fails`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pr := api.MergePR{Ticket: "DEV-1", Repo: "o/r", PR: 4, Title: "Fix login", FixesRed: tt.fixes}
			if got := prLine(pr); got != tt.want {
				t.Errorf("prLine = %q, want %q", got, tt.want)
			}
		})
	}
}
