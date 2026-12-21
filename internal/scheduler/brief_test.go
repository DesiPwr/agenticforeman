package scheduler

import (
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The builder is told plainly never to change a repo's tooling to make
// afm's checks pass, and to report a check that cannot run as blocked.
func TestBuilderBriefForbidsToolingChanges(t *testing.T) {
	t.Parallel()
	b := builderBrief(sandbox.Sandbox{Branch: "afm/dev-1", Key: "DEV-1"}, "", nil, nil)
	for _, want := range []string{
		"Never add or change build tooling, CI, Makefiles or READMEs to make afm's checks run or pass",
		"a check that cannot run is reported as blocked",
		"extend the repo's existing setup for the code the ticket adds",
		"state the reason in its commit message",
		review.ToolingRule,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("brief lacks %q:\n%s", want, b)
		}
	}
}

// The pull request says which rule allowed each tooling change.
func TestWithToolingNotes(t *testing.T) {
	t.Parallel()
	notes := []review.Finding{{Severity: review.ShouldFix, File: "Makefile", Summary: "Tooling change allowed: the narrower rule decided"}}
	got := withToolingNotes("Built it.", notes)
	for _, want := range []string{"Built it.", "## Tooling changes", "- Makefile: Tooling change allowed: the narrower rule decided"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
	if got := withToolingNotes("Built it.", nil); got != "Built it." {
		t.Errorf("summary with no notes = %q, want it unchanged", got)
	}
}

func TestContractsBrief(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		surface store.Surface
		want    []string
		notWant []string
	}{
		{name: "the repo keeps contracts", surface: store.Surface{Name: "api", Paths: []string{"api/**"}, Contract: "api/openapi.yaml"},
			want: []string{"- api (api/**): api/openapi.yaml"}},
		{name: "the repo keeps none", surface: store.Surface{Name: "api", Paths: []string{"api/**"}},
			want:    []string{"- api (api/**): no contract file", "afm keeps it", "unless the ticket's criteria ask for one"},
			notWant: []string{"docs/contracts/api.md"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := contractsBrief([]store.Surface{tt.surface})
			for _, w := range tt.want {
				if !strings.Contains(b, w) {
					t.Errorf("brief lacks %q:\n%s", w, b)
				}
			}
			for _, w := range tt.notWant {
				if strings.Contains(b, w) {
					t.Errorf("brief has %q:\n%s", w, b)
				}
			}
		})
	}
}
