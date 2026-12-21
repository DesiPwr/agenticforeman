package app

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func TestTicketsProject(t *testing.T) {
	t.Parallel()
	under := func(keys ...string) *fakeLister {
		set := tracker.ReadySet{}
		for _, k := range keys {
			key, parent, _ := strings.Cut(k, "<")
			set.Ready = append(set.Ready, tracker.Ticket{Key: key, Parent: parent})
		}
		return &fakeLister{set: set}
	}
	tests := []struct {
		name    string
		tr      readyLister
		project string
		tickets []string
		want    string
	}{
		{"tickets with no project given share one", pickedTracker(t), "", []string{"T-1", "T-4"}, "Billing"},
		{"tickets under two projects", pickedTracker(t), "", []string{"T-1", "T-2"}, ""},
		{"a ticket not ready still names its project", pickedTracker(t), "", []string{"T-1", "T-3"}, "Billing"},
		{"tickets under one parent epic", under("XY-1<XY-850", "XY-2<XY-850"), "", []string{"XY-1", "XY-2"}, "XY-850"},
		{"tickets under two epics", under("XY-1<XY-850", "XY-2<XY-900"), "", []string{"XY-1", "XY-2"}, ""},
		{"a ticket under no epic", under("XY-1<XY-850", "XY-2"), "", []string{"XY-1", "XY-2"}, ""},
		{"no tickets and no project", mustNotList{t}, "", nil, ""},
		{"a project given is kept", mustNotList{t}, "Ops", []string{"T-1"}, "Ops"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ticketsProject(context.Background(), tt.tr, tracker.Query{Team: "T", Project: tt.project, State: "Todo", Keys: tt.tickets})
			if err != nil || got != tt.want {
				t.Fatalf("ticketsProject = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

type mustNotList struct{ t *testing.T }

func (m mustNotList) ListReady(context.Context, tracker.Query) (tracker.ReadySet, error) {
	m.t.Error("the tracker was asked, with a project given or no tickets")
	return tracker.ReadySet{}, nil
}

// POST /runs with tickets and no tracker project starts the run with the
// project the tickets share, which the run then shows.
func TestServerStartsARunOfTicketsWithTheirProject(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		tickets []string
		want    string
	}{
		{"tickets sharing a project", []string{"T-1", "T-4"}, "Billing"},
		{"tickets under two projects", []string{"T-1", "T-2"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newBackendFixture(t)
			tr := pickedTracker(t)
			f.b.cfg.Ready = func(pack.Pack) (readyLister, error) { return tr, nil }
			var got cli.RunOptions
			f.b.start = func(ctx context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
				got = o
				r, err := f.st.CreateRun(ctx, store.Run{Epic: o.Project, StartedBy: "n", State: store.RunRunning, Repo: o.GitHubRepo})
				return r, func(context.Context) error { return nil }, err
			}
			o := runWithoutChecks("o/r", repoWith(t, "lint:\n\ttrue\ntest:\n\ttrue\n"))
			o.Project, o.Team, o.Tickets = "", "T", tt.tickets
			run, err := apiClient(t, f.b).StartRun(context.Background(), o)
			if err != nil {
				t.Fatalf("StartRun = %v", err)
			}
			if got.Project != tt.want || run.Epic != tt.want {
				t.Errorf("run started with project %q, shows %q; want %q", got.Project, run.Epic, tt.want)
			}
			shown, err := f.b.RunStatus(context.Background(), api.RunRef(run.ID))
			if err != nil || shown.Run.Epic != tt.want {
				t.Errorf("GET /runs/%d shows project %q (%v), want %q", run.ID, shown.Run.Epic, err, tt.want)
			}
		})
	}
}

// POST /plans with tickets and no tracker project plans them under the
// project they share, and its run options are accepted.
func TestServerPlansTicketsWithTheirProject(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	tr := pickedTracker(t)
	f.b.cfg.Ready = func(pack.Pack) (readyLister, error) { return tr, nil }
	var got cli.PlanOptions
	f.b.plan = func(_ context.Context, o cli.PlanOptions, _ io.Writer) error {
		got = o
		return nil
	}
	ro := runWithoutChecks("o/r", repoWith(t, "lint:\n\ttrue\ntest:\n\ttrue\n"))
	ro.Project, ro.Team = "", "T"
	o := cli.PlanOptions{Mode: cli.PlanMake, Team: "T", GitHubRepo: "o/r", Repo: ro.Repo, ReadyState: "Todo", Tickets: []string{"T-1", "T-4"}, Run: &ro, By: "n"}
	if _, err := apiClient(t, f.b).Plan(context.Background(), o); err != nil {
		t.Fatalf("Plan = %v", err)
	}
	if got.Project != "Billing" || got.Run == nil || got.Run.Project != "Billing" {
		t.Errorf("planned with project %q, run project %+v; want Billing for both", got.Project, got.Run)
	}
}

// Without tickets, a run with no tracker project is still refused.
func TestServerRefusesARunOfNoTicketsAndNoProject(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.start = func(context.Context, cli.RunOptions) (store.Run, buildFunc, error) {
		t.Fatal("a run with no project and no tickets started")
		return store.Run{}, nil, nil
	}
	o := runWithoutChecks("o/r", repoWith(t, "lint:\n\ttrue\ntest:\n\ttrue\n"))
	o.Project = ""
	_, err := apiClient(t, f.b).StartRun(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "run option --project is required") {
		t.Fatalf("StartRun = %v, want today's refusal", err)
	}
}
