package app

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// A continued run builds its gate from the checks its pack and project give
// now: those filled in when it started are read again, those given with it
// are kept, and a change is recorded once, naming what went and what came.
func TestContinueRunReadsTheCurrentChecks(t *testing.T) {
	t.Parallel()
	recipe := pack.Recipe{Name: "ss", Repo: "acme/ss", Checks: []string{"afm-ss-targeted"}}
	tests := []struct {
		name      string
		started   cli.RunOptions
		project   *cli.RunOptions // the project as it is now, if the run has one
		wantCheck []string
		wantStack []string
		want      *api.ChecksChanged // the event, or nil for none
	}{
		{
			name: "the pack's in-stack check changed",
			started: cli.RunOptions{GitHubRepo: "acme/ss", StackChecks: []string{"afm-ss-integration"},
				ChecksFilled: true, StackChecksFilled: true},
			wantStack: []string{"afm-ss-targeted"},
			want:      &api.ChecksChanged{Removed: []string{"in-stack: afm-ss-integration"}, Added: []string{"in-stack: afm-ss-targeted"}},
		},
		{
			name: "no change",
			started: cli.RunOptions{GitHubRepo: "acme/ss", StackChecks: []string{"afm-ss-targeted"},
				ChecksFilled: true, StackChecksFilled: true},
			wantStack: []string{"afm-ss-targeted"},
		},
		{
			name: "checks given with the run are kept",
			started: cli.RunOptions{GitHubRepo: "acme/ss", Checks: []string{"make ci"},
				StackChecks: []string{"afm-ss-integration"}},
			wantCheck: []string{"make ci"},
			wantStack: []string{"afm-ss-integration"},
		},
		{
			name: "the project's check changed",
			started: cli.RunOptions{ProjectName: "ss", GitHubRepo: "acme/ss", Checks: []string{"make lint"},
				StackChecks: []string{"afm-ss-targeted"}, ChecksFilled: true, StackChecksFilled: true},
			project:   &cli.RunOptions{GitHubRepo: "acme/ss", Checks: []string{"make lint", "make vet"}},
			wantCheck: []string{"make lint", "make vet"},
			wantStack: []string{"afm-ss-targeted"},
			want:      &api.ChecksChanged{Added: []string{"make vet"}},
		},
		{
			name: "the run's repo is another of the project's, with its own checks",
			started: cli.RunOptions{ProjectName: "ss", GitHubRepo: "acme/ss", Checks: []string{"make ss"},
				StackChecks: []string{"afm-ss-targeted"}, ChecksFilled: true, StackChecksFilled: true},
			project: &cli.RunOptions{GitHubRepo: "acme/main", Checks: []string{"make test"},
				OtherRepos: []api.RepoOptions{{GitHubRepo: "acme/ss", Checks: []string{"make ss", "make ss-vet"}}}},
			wantCheck: []string{"make ss", "make ss-vet"},
			wantStack: []string{"afm-ss-targeted"},
			want:      &api.ChecksChanged{Added: []string{"make ss-vet"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newBackendFixture(t)
			p := pack.Default()
			p.Stacks = []pack.Recipe{recipe}
			f.b.cfg.Pack = p
			if tt.project != nil {
				keepProject(t, f.st, tt.started.ProjectName, *tt.project)
			}
			got := continueStartedWith(t, f, tt.started)
			if !slices.Equal(got.Checks, tt.wantCheck) || !slices.Equal(got.StackChecks, tt.wantStack) {
				t.Errorf("continued with checks %q and in-stack %q, want %q and %q", got.Checks, got.StackChecks, tt.wantCheck, tt.wantStack)
			}
			checkChecksEvent(t, f, tt.want)
		})
	}
}

// A continued run takes the setup checks its pack's recipe names now, as
// it takes the recipe's in-stack checks.
func TestContinueRunReadsTheCurrentSetupChecks(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	p := pack.Default()
	p.Stacks = []pack.Recipe{{Name: "dp", Repo: "acme/dp", Checks: []string{"afm-dp-setup", "afm-dp-targeted"},
		SetupChecks: []string{"afm-dp-setup"}}}
	f.b.cfg.Pack = p
	got := continueStartedWith(t, f, cli.RunOptions{GitHubRepo: "acme/dp", StackChecks: []string{"afm-dp-setup", "afm-dp-targeted"},
		ChecksFilled: true, StackChecksFilled: true})
	if !slices.Equal(got.StackSetupChecks, []string{"afm-dp-setup"}) {
		t.Errorf("continued with setup checks %q, want [afm-dp-setup]", got.StackSetupChecks)
	}
}

// A continued run's checks, in-stack ones included, take its project's
// check_timeout as it is now, unless the run was given its own.
func TestContinueRunReadsTheCurrentCheckTimeout(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		started cli.RunOptions
		project *cli.RunOptions
		want    time.Duration
	}{
		{
			name:    "changed on the project since the run started",
			started: cli.RunOptions{ProjectName: "ss", GitHubRepo: "acme/ss", CheckTimeout: 30 * time.Minute},
			project: &cli.RunOptions{GitHubRepo: "acme/ss", CheckTimeout: time.Hour},
			want:    time.Hour,
		},
		{
			name: "given with the run",
			started: cli.RunOptions{ProjectName: "ss", GitHubRepo: "acme/ss", CheckTimeout: 30 * time.Minute,
				CheckTimeoutGiven: true},
			project: &cli.RunOptions{GitHubRepo: "acme/ss", CheckTimeout: time.Hour},
			want:    30 * time.Minute,
		},
		{
			name:    "a project with none of its own",
			started: cli.RunOptions{ProjectName: "ss", GitHubRepo: "acme/ss", CheckTimeout: 30 * time.Minute},
			project: &cli.RunOptions{GitHubRepo: "acme/ss"},
			want:    30 * time.Minute,
		},
		{
			name:    "a run with no project",
			started: cli.RunOptions{GitHubRepo: "acme/ss", CheckTimeout: 30 * time.Minute},
			want:    30 * time.Minute,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newBackendFixture(t)
			if tt.project != nil {
				keepProject(t, f.st, tt.started.ProjectName, *tt.project)
			}
			if got := continueStartedWith(t, f, tt.started).CheckTimeout; got != tt.want {
				t.Errorf("continued with check timeout %s, want %s", got, tt.want)
			}
		})
	}
}

// continueStartedWith keeps started as the options f's run started with,
// continues the run, and returns the options it continued with.
func continueStartedWith(t *testing.T, f *backendFixture, started cli.RunOptions) cli.RunOptions {
	t.Helper()
	ctx := context.Background()
	s := newStarts(f.st)
	f.b.start = s.start
	started.Project = "AgenticForeman 0.1"
	body, err := json.Marshal(started)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRunStart(ctx, f.run.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.ContinueRun(ctx, api.RunRef(f.run.ID), api.ContinueOptions{}); err != nil {
		t.Fatalf("ContinueRun: %v", err)
	}
	all := s.all()
	if len(all) != 1 {
		t.Fatalf("starts = %+v, want one", all)
	}
	return all[0]
}

// checkChecksEvent checks the run recorded want as its one checks_changed
// event, or none when want is nil.
func checkChecksEvent(t *testing.T, f *backendFixture, want *api.ChecksChanged) {
	t.Helper()
	evs, err := f.st.ListSubjectEvents(context.Background(), f.run.ID, "run", api.EventChecksChanged)
	if err != nil {
		t.Fatal(err)
	}
	if want == nil {
		if len(evs) != 0 {
			t.Errorf("events = %+v, want none for checks that did not change", evs)
		}
		return
	}
	if len(evs) != 1 {
		t.Fatalf("events = %+v, want one naming the checks removed and added", evs)
	}
	var got api.ChecksChanged
	if err := json.Unmarshal([]byte(evs[0].Body), &got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Removed, want.Removed) || !slices.Equal(got.Added, want.Added) {
		t.Errorf("event = %+v, want %+v", got, *want)
	}
}

// A start marks the checks it fills, and only those, so a continue reads
// them again and keeps those the run was given.
func TestWithRecipeMarksTheChecksItFills(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	p := pack.Default()
	p.Stacks = []pack.Recipe{{Name: "ss", Repo: "acme/ss", Checks: []string{"afm-ss-targeted"}}}
	f.b.cfg.Pack = p
	for _, tt := range []struct {
		name                string
		o                   cli.RunOptions
		wantFill, wantStack bool
	}{
		{"filled from the pack", cli.RunOptions{GitHubRepo: "acme/ss"}, true, true},
		{"given with the run", cli.RunOptions{GitHubRepo: "acme/ss", Checks: []string{"make ci"}, StackChecks: []string{"make e2e"}}, false, false},
		{"filled from a project", cli.RunOptions{GitHubRepo: "acme/ss", Checks: []string{"make ci"}, ChecksFilled: true}, true, true},
	} {
		got, err := f.b.WithRecipe(context.Background(), tt.o)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got.ChecksFilled != tt.wantFill || got.StackChecksFilled != tt.wantStack {
			t.Errorf("%s: filled = %t, %t; want %t, %t", tt.name, got.ChecksFilled, got.StackChecksFilled, tt.wantFill, tt.wantStack)
		}
	}
}

// A run an older afm stored without its project name, whose repo
// has exactly one kept project, continues as that project's: its checks
// and check timeout are the project's as they are now, the change is
// logged once on the run, and the name is kept from then on.
func TestContinueRunTakesTheRepoKeptProject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	checks := []string{"make lint", "make web-check"}
	keepProject(t, f.st, "ss", cli.RunOptions{GitHubRepo: "acme/ss", Checks: checks, CheckTimeout: time.Hour})
	got := continueStartedWith(t, f, cli.RunOptions{GitHubRepo: "acme/ss", Checks: checks, ChecksFilled: true,
		CheckTimeout: 30 * time.Minute})
	if got.ProjectName != "ss" || !slices.Equal(got.Checks, checks) || got.CheckTimeout != time.Hour {
		t.Errorf("continued with project %q, checks %q, check timeout %s; want ss, its checks %q and 1h",
			got.ProjectName, got.Checks, got.CheckTimeout, checks)
	}
	checkChecksEvent(t, f, nil)
	if kept := keptRunStart(t, f, f.run.ID).ProjectName; kept != "ss" {
		t.Errorf("run_starts keeps project %q, want ss from then on", kept)
	}
	evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, "run", EventProjectTaken)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Body != "ss" {
		t.Errorf("events = %+v, want one naming project ss", evs)
	}
}
