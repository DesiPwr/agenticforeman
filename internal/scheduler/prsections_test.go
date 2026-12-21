package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The sections a builder wrote with pr_section go with the
// next push of its branch, for afm to write into the pull request.
func TestPublishCarriesTheBuildersPRSections(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-2")
	if err := r.store.SetPRSection(ctx, store.PRSection{RunID: r.runID, TicketKey: "DEV-2", Heading: "Tickets to file", Markdown: "- XY-4100"}); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, runAsync(ctx, r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []ship.Section{{Heading: "Tickets to file", Markdown: "- XY-4100"}}
	if got := r.shipper.work("DEV-2").Sections; !slices.Equal(got, want) {
		t.Errorf("published sections = %+v, want %+v", got, want)
	}
}

// A CI fix round whose failing check asks for description content tells
// the builder it can write a section with pr_section; one that does not
// leaves the tool out.
func TestCIFixPromptNamesPRSectionWhenACheckAsksForDescriptionContent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		failed  github.FailedCheck
		comment string
		want    bool
	}{
		{name: "a log asking for the PR description", want: true,
			failed: github.FailedCheck{Name: "requirements", Log: "The PR description has no 'Tickets to file' heading"}},
		{name: "a review comment asking for the pull request body", want: true,
			failed: github.FailedCheck{Name: "requirements-review"}, comment: "Blocked: add the follow-up tickets to the pull request body."},
		{name: "a failing test",
			failed: github.FailedCheck{Name: "test", Log: "--- FAIL: TestLogin"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			comments := map[string]string{}
			if tt.comment != "" {
				comments[tt.failed.Name] = tt.comment
			}
			got := ciFixPrompt(574, []github.FailedCheck{tt.failed}, comments, nil, 1, 2)
			if has := strings.Contains(got, "pr_section"); has != tt.want {
				t.Errorf("prompt names pr_section = %v, want %v:\n%s", has, tt.want, got)
			}
		})
	}
}
