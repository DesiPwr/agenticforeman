package plan

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The plan's note says how to name a local-only check for the
// run's project: the pack's [ci] local_only when it has a pack, else the
// project's own setting.
func TestLocalOnlyNoteNamesWhereToNameTheCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, project, want, not string
	}{
		{"a pack", "", "the pack's [ci] local_only", "afm project set"},
		{"a project without a pack", "web", "afm project set web ci_local_only=<command>", "[ci] local_only"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := Plan{Tickets: []Entry{{Ticket: Ticket{Key: "BILL-12", LocalOnly: []string{"the e2e suite passes"}}}}, Order: []string{"BILL-12"},
				LocalOnlyProject: tt.project}
			var b strings.Builder
			formatLocalOnly(&b, p)
			if out := b.String(); !strings.Contains(out, tt.want) || strings.Contains(out, tt.not) {
				t.Errorf("note = %q, want %q and not %q", out, tt.want, tt.not)
			}
		})
	}
}

// The planner records the project to name only when the run's project has
// no pack.
func TestPlannerRecordsTheProjectWithoutAPack(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		cfg    PlannerConfig
		wantIn string
	}{
		{"no pack", PlannerConfig{Project: "web", NoPack: true}, "web"},
		{"a pack", PlannerConfig{Project: "web"}, ""},
		{"no project", PlannerConfig{NoPack: true}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, r := openStore(t)
			repo := t.TempDir()
			gitRepo(t, repo)
			rt := &fakeRunner{replies: []string{invoiceSurfaces, classify("consumes", "M"), classify("produces", "L"), classify("consumes", "S")}}
			cfg := tt.cfg
			cfg.RunID, cfg.Repo = r.ID, repo
			pl, err := NewPlanner(newArchitect(t, st, r.ID, rt), st, cfg)
			if err != nil {
				t.Fatal(err)
			}
			p, err := pl.Plan(context.Background(), samplePlanTickets())
			if err != nil {
				t.Fatal(err)
			}
			if p.LocalOnlyProject != tt.wantIn {
				t.Errorf("LocalOnlyProject = %q, want %q", p.LocalOnlyProject, tt.wantIn)
			}
		})
	}
}

func TestLocalOnlyCriteria(t *testing.T) {
	t.Parallel()
	notOnPR := []string{"E2E", "e2e"}
	tests := []struct {
		criterion string
		flagged   bool
	}{
		{"The new flows pass in the e2e suite, run with make e2e", true},
		{"The E2E workflow passes on the pull request", true},
		{"CI's e2e check passes", true},
		{"The settings page renders the e2e2 banner", false},
		{"make test passes", false},
		{"Playwright covers the login flow", false},
	}
	for _, tt := range tests {
		got := LocalOnlyCriteria("## Acceptance criteria\n\n* "+tt.criterion+"\n* the API returns totals", notOnPR)
		if tt.flagged != slices.Equal(got, []string{tt.criterion}) || (!tt.flagged && len(got) != 0) {
			t.Errorf("LocalOnlyCriteria(%q) = %q, want flagged %v", tt.criterion, got, tt.flagged)
		}
	}
	if got := LocalOnlyCriteria("## Acceptance criteria\n\n* e2e passes", nil); len(got) != 0 {
		t.Errorf("with no check outside pull requests nothing is flagged, got %q", got)
	}
}

// A ticket's criteria named the e2e suite, whose workflow
// runs only by hand. The plan says so, so nobody expects afm to wait for
// it on GitHub.
func TestPlannerFlagsACriterionNamingACheckNoPullRequestRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	wf := filepath.Join(repo, ".github", "workflows")
	if err := os.MkdirAll(wf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wf, "e2e.yml"), []byte("name: E2E\non:\n  workflow_dispatch:\njobs:\n  e2e:\n    runs-on: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRunner{replies: []string{invoiceSurfaces, classify("consumes", "M"), classify("produces", "L"), classify("consumes", "S")}}
	tickets := samplePlanTickets()
	crit := "the new flows pass in the e2e suite"
	tickets[1].Description = "## Acceptance criteria\n- " + crit + "\n- the API returns totals"
	p, err := newPlanner(t, st, r.ID, rt, repo).Plan(ctx, tickets)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := p.Ticket("BILL-12")
	if !slices.Equal(e.LocalOnly, []string{crit}) {
		t.Errorf("BILL-12's local-only criteria = %q, want %q", e.LocalOnly, crit)
	}
	out := Format(store.Run{ID: r.ID, Epic: "Billing"}, p, store.Plan{}, nil)
	for _, want := range []string{"no workflow runs on pull requests", "BILL-12: " + crit, "run_check", "local_only"} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
}
