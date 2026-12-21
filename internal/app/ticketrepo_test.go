package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestRepoMatches(t *testing.T) {
	t.Parallel()
	o := api.RunOptions{ProjectName: "billing", GitHubRepo: "Acme/Core-Services", Repo: "/src/core-services/"}
	for _, tc := range []struct {
		repo string
		want bool
	}{
		{"core-services", true},
		{"acme/core-services", true},
		{"/src/core-services", true},
		{"Billing", true},
		{"globex-web", false},
		{"other/core-services", false},
		{"", false},
	} {
		if got := repoMatches(o, tc.repo); got != tc.want {
			t.Errorf("repoMatches(%q) = %v, want %v", tc.repo, got, tc.want)
		}
	}
}

// draftedTickets keeps an intake whose drafts were created as the given
// tickets, each for its repo.
func draftedTickets(t *testing.T, st *store.Store, repos map[string]string) {
	t.Helper()
	ctx := context.Background()
	d, err := st.CreateIntake(ctx, store.IntakeDoc{Name: "prd", Version: "1", Epic: "ORBIT-1", Format: "markdown", Text: "x"},
		[]store.IntakeClause{{ID: "prd@v1#1.s1", Requirement: "1", Sentence: 1, Text: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	var ds []store.IntakeDraft
	for key, repo := range repos {
		ds = append(ds, store.IntakeDraft{ID: key, Summary: key, Repo: repo, Criteria: []string{"c"}, Clauses: []string{"prd@v1#1.s1"}})
	}
	if err := st.SaveIntakeDrafts(ctx, d.ID, ds, nil); err != nil {
		t.Fatal(err)
	}
	for i := range ds {
		ds[i].State, ds[i].Ticket = "created", ds[i].ID
	}
	if err := st.UpdateIntakeDrafts(ctx, d.ID, ds); err != nil {
		t.Fatal(err)
	}
}

// A ticket drafted for a repo the run's project does not have is never
// planned into that run.
func TestStartRunRefusesATicketDraftedForAnotherRepo(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	draftedTickets(t, f.st, map[string]string{"ORBIT-2": "core-services", "ORBIT-3": "globex-web"})
	o := cli.RunOptions{ProjectName: "ss", Project: "ORBIT", GitHubRepo: "acme/core-services", Repo: "/src/core-services",
		Tickets: []string{"ORBIT-2", "ORBIT-3", "ORBIT-9"}}
	_, err := f.b.StartRun(context.Background(), o)
	if !errors.Is(err, api.ErrInvalid) || !strings.Contains(err.Error(), "ORBIT-3 was drafted for globex-web") {
		t.Fatalf("StartRun = %v; want ORBIT-3 refused for its repo", err)
	}
	if strings.Contains(err.Error(), "ORBIT-2") || strings.Contains(err.Error(), "ORBIT-9") {
		t.Errorf("refusal %q names a ticket of this repo, or one no intake drafted", err)
	}
	if err := f.b.checkTicketRepos(context.Background(), cli.RunOptions{GitHubRepo: "acme/core-services",
		Tickets: []string{"ORBIT-2", "ORBIT-9"}}); err != nil {
		t.Errorf("tickets of the run's repo and one no intake drafted: %v, want none refused", err)
	}
}
