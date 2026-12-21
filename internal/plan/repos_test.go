package plan

import (
	"context"
	"strings"
	"testing"
)

func TestTicketRepoTakesEachSourceInOrder(t *testing.T) {
	t.Parallel()
	two := []string{"o/core-services", "o/globex-web"}
	tests := []struct {
		name, planned, description string
		repos                      []string
		want, why, err             string
	}{
		{name: "the plan's ticket first", planned: "o/globex-web", description: "Repo: o/core-services\n", repos: two, want: "o/globex-web", why: "its plan names it"},
		{name: "then the description's Repo line", description: "Repo: o/globex-web\nSize: S\n", repos: two, want: "o/globex-web", why: "its Repo: line"},
		{name: "a Repo line naming only the repo", description: "Size: M\nRepo: Core-Services\n", repos: two, want: "o/core-services", why: "its Repo: line"},
		{name: "then the run's only repo", description: "no repo line", repos: []string{"o/afm"}, want: "o/afm", why: "the run's only repo"},
		{name: "a one-repo run ignores a Repo line it does not hold", description: "Repo: elsewhere\n", repos: []string{"o/afm"}, want: "o/afm", why: "the run's only repo"},
		{name: "a run with no repos", repos: nil, want: ""},
		// The architect places it from what the ticket names.
		{name: "a multi-repo run leaves it to the architect", description: "no repo line", repos: two, want: ""},
		{name: "a multi-repo run does not hold the named repo", description: "Repo: o/other\n", repos: two, err: "o/other"},
		{name: "a planned repo the run does not hold", planned: "o/other", repos: two, err: "o/other"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, why, err := TicketRepo("DEV-9", tt.planned, tt.description, tt.repos)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) || !strings.Contains(err.Error(), "DEV-9") {
					t.Fatalf("TicketRepo = %q, %v; want an error naming DEV-9 and %s", got, err, tt.err)
				}
				return
			}
			if err != nil || got != tt.want || why != tt.why {
				t.Fatalf("TicketRepo = %q, %q, %v; want %q, %q", got, why, err, tt.want, tt.why)
			}
		})
	}
}

func TestAssignReposRefusesEveryTicketNamingARepoTheRunLacks(t *testing.T) {
	t.Parallel()
	two := []string{"o/api", "o/web"}
	tickets := []Ticket{
		{Key: "A-1", Description: "Repo: o/web\n"},
		{Key: "A-2", Description: "Repo: o/other\n"},
		{Key: "A-3", Repo: "o/api"},
		{Key: "A-4", Repo: "o/gone"},
		{Key: "A-5"},
	}
	if _, err := AssignRepos(tickets, two); err == nil || !strings.Contains(err.Error(), "A-2") || !strings.Contains(err.Error(), "A-4") {
		t.Fatalf("AssignRepos: err = %v, want both A-2 and A-4 named", err)
	}
	got, err := AssignRepos([]Ticket{tickets[0], tickets[2], tickets[4]}, two)
	if err != nil || got[0].Repo != "o/web" || got[0].RepoWhy != "its Repo: line" || tickets[0].Repo != "" {
		t.Fatalf("AssignRepos = %+v, %v; want A-1 in o/web by its Repo: line and the input left alone", got, err)
	}
	// A ticket with no Repo: line is left for the architect to place.
	if got[2].Repo != "" {
		t.Fatalf("A-5 repo = %q, want none yet", got[2].Repo)
	}
	one, err := AssignRepos([]Ticket{{Key: "B-1"}}, []string{"o/afm"})
	if err != nil || one[0].Repo != "o/afm" {
		t.Fatalf("AssignRepos one-repo = %+v, %v; want o/afm", one, err)
	}
}

func TestPlannerKeepsEachTicketsRepo(t *testing.T) {
	t.Parallel()
	st, r := openStore(t)
	repo := t.TempDir()
	if _, err := WriteSurfaceMap(repo, SurfaceMap{Tickets: []string{"A-1"}}); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRunner{replies: []string{`{"choices": {"size": "S"}, "reason": "r"}`}}
	p, err := newPlanner(t, st, r.ID, rt, repo).Plan(context.Background(), []Ticket{{Key: "A-1", Repo: "o/web"}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if e, _ := p.Ticket("A-1"); e.Repo != "o/web" {
		t.Errorf("planned A-1 repo = %q, want o/web", e.Repo)
	}
	saved, _ := st.GetPlan(context.Background(), r.ID)
	if !strings.Contains(saved.Body, `"repo":"o/web"`) {
		t.Errorf("saved plan does not keep the repo: %s", saved.Body)
	}
}

// xy4055Routing is the routing text XY-4055 came with:
// the repo, then the files it changes and a blocker note.
const xy4055Routing = "etl-jobs (`fleet_flow/repository/mixins/_plate_hand_overs.py`; " +
	"`export_flow/repository/postgres.py` `apply_plate_hand_overs`). " +
	"Blocked by the core-services rule, which must merge first."

// A routing that names the repo and then says more still names
// that repo, so the ticket is built in it rather than left out.
func TestARepoNamedWithReasonTextIsStillThatRepo(t *testing.T) {
	t.Parallel()
	repos := []string{"Globex-Corp/etl-jobs", "o/core-services"}
	tests := []struct{ name, text, want string }{
		{name: "XY-4055's routing", text: xy4055Routing, want: "etl-jobs"},
		{name: "the name alone", text: "etl-jobs", want: "etl-jobs"},
		{name: "owner and name in backticks", text: "`o/core-services`, for its rule", want: "o/core-services"},
		{name: "a name and a colon", text: "etl-jobs: the flows", want: "etl-jobs"},
		{name: "nothing", text: "  ", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RepoName(tt.text); got != tt.want {
				t.Fatalf("RepoName(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
	if !HoldsRepo(xy4055Routing, repos) {
		t.Errorf("HoldsRepo(XY-4055's routing) = false, want etl-jobs held")
	}
	if got := NamedRepo("Size: M\nRepo: " + xy4055Routing + "\n"); got != "etl-jobs" {
		t.Errorf("NamedRepo = %q, want etl-jobs", got)
	}
	for _, src := range []struct{ planned, description string }{{planned: xy4055Routing}, {description: "Repo: " + xy4055Routing}} {
		got, _, err := TicketRepo("XY-4055", src.planned, src.description, repos)
		if err != nil || got != repos[0] {
			t.Errorf("TicketRepo(%+v) = %q, %v; want %s", src, got, err, repos[0])
		}
	}
}
