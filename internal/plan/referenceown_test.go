package plan

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Seen 14 Dec 2026: a bug ticket read "<repo> origin/staging at <sha> when
// read", its own repo where QA saw the bug, and was held as needing a
// reference repo. The repo a ticket builds in is its builder's worktree, so
// naming it, by owner/name or as origin/<branch> at a commit it has, holds
// nothing; a repo that truly is missing still is.
func TestReferenceCheckLeavesTheRunsOwnRepo(t *testing.T) {
	t.Parallel()
	repo, commit := refClone(t)
	git(t, repo, "remote", "add", "origin", "https://github.com/acme/web.git")
	cases := []struct {
		name string
		desc string
		held bool
	}{
		{"own repo by name", "Seen on acme/web at " + commit[:8] + ".", false},
		{"own repo by name in another case", "Seen on Acme/Web@main.", false},
		{"origin branch at a commit the repo has", "Environment: web origin/staging at " + commit[:10] + " when read.", false},
		{"origin branch at a ref the repo has", "Environment: origin/staging@main.", false},
		{"origin branch at a commit the repo lacks", "Environment: origin/staging at 0bad0bad when read.", true},
		{"a repo truly missing", "Copy the rules from other/designs at 1234abcd.", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			held, asked := checkOwnRepo(t, repo, c.desc)
			if held != c.held || asked != c.held {
				t.Errorf("held %v, asked %v; want both %v", held, asked, c.held)
			}
		})
	}
}

// checkOwnRepo runs the reference check on one ticket described by desc,
// in a run building acme/web from repo, and says whether it held the
// ticket and whether it asked a person.
func checkOwnRepo(t *testing.T, repo, desc string) (held, asked bool) {
	t.Helper()
	ctx := context.Background()
	st, r := openStore(t)
	p, err := NewPlanner(newArchitect(t, st, r.ID, &fakeRunner{}), st, PlannerConfig{RunID: r.ID, Repo: repo, GitHubRepo: "acme/web"})
	if err != nil {
		t.Fatal(err)
	}
	_, hs, err := p.checkReferences(ctx, []Ticket{{Key: "BUG-1", Title: "Bug", Description: desc}})
	if err != nil {
		t.Fatal(err)
	}
	ds, err := st.TicketPersonDecisions(ctx, "BUG-1")
	if err != nil {
		t.Fatal(err)
	}
	return len(hs) == 1, len(ds) == 1
}

// Seen 14 Dec 2026: a ticket's unlisted-repo question was answered "Build
// without it", its criteria then changed, and each new plan of it asked
// the same question again, three times in an hour. An answer holds for the
// same mention in every later plan of the ticket; a new mention of a
// different repo is still asked about, alone.
func TestAnsweredReferenceQuestionHoldsAcrossPlans(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openStore(t)
	repo := t.TempDir()
	gitRepo(t, repo)
	desc := "Copy the staging rules from acme/shared at 7b6ae48."
	if _, held := planBill12(t, st, repo, desc).Held("BILL-12"); !held {
		t.Fatal("BILL-12 is not held on its unlisted repo")
	}
	ds, err := st.TicketPersonDecisions(ctx, "BILL-12")
	if err != nil || len(ds) != 1 {
		t.Fatalf("questions on BILL-12 = %+v, %v; want one", ds, err)
	}
	if _, err := decision.Answer(ctx, st, ds[0].ID, "2", "", "naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}

	// The criteria change and the ticket is planned anew, in a new run.
	desc += " Criterion two split off."
	if why, held := planBill12(t, st, repo, desc).Held("BILL-12"); held {
		t.Errorf("BILL-12 held again: %q", why)
	}
	if ds, _ := st.TicketPersonDecisions(ctx, "BILL-12"); len(ds) != 1 {
		t.Errorf("questions on BILL-12 = %d, want no new one", len(ds))
	}

	// A different repo named later is still asked about, and only it.
	if _, held := planBill12(t, st, repo, desc+" Specs in acme/specs at abcd1234.").Held("BILL-12"); !held {
		t.Error("BILL-12 is not held on a newly named repo")
	}
	ds, _ = st.TicketPersonDecisions(ctx, "BILL-12")
	if len(ds) != 2 {
		t.Fatalf("questions on BILL-12 = %d, want a new one", len(ds))
	}
	if q := ds[0].Question; !strings.Contains(q, "acme/specs at abcd1234") || strings.Contains(q, "acme/shared") {
		t.Errorf("new question = %q, want it about acme/specs only", q)
	}
}

// planBill12 plans BILL-12, described by desc, in a new run of repo.
func planBill12(t *testing.T, st *store.Store, repo, desc string) Plan {
	t.Helper()
	ctx := context.Background()
	r, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "naresh", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	rt := &fakeRunner{replies: []string{invoiceSurfaces, classify("produces", "M")}}
	p, err := NewPlanner(newArchitect(t, st, r.ID, rt), st, PlannerConfig{RunID: r.ID, Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	pl, err := p.Plan(ctx, []Ticket{{Key: "BILL-12", Title: "Invoice API", Description: desc}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return pl
}

// An answer that adds the repo to the pack, or no answer yet, keeps
// nothing: only "Build without it" covers a mention in a later plan.
func TestOnlyBuildWithoutItCoversAMention(t *testing.T) {
	t.Parallel()
	q := "BILL-12 reads acme/shared at 7b6ae48, acme/x at main, which the pack does not list as a reference repo. How should its builder get it?"
	shared := store.PersonDecision{Question: q, State: store.PersonDecisionAnswered, Answer: 2, Options: []string{"add", "without"}}
	cases := []struct {
		name string
		d    store.PersonDecision
		m    string
		want bool
	}{
		{"built without it", shared, "acme/shared at 7b6ae48", true},
		{"second of two named", shared, "acme/x at main", true},
		{"another commit", shared, "acme/shared at 7b6ae4", false},
		{"added to the pack", store.PersonDecision{Question: q, State: store.PersonDecisionAnswered, Answer: 1}, "acme/shared at 7b6ae48", false},
		{"still open", store.PersonDecision{Question: q, State: store.PersonDecisionOpen}, "acme/shared at 7b6ae48", false},
		{"another ticket", store.PersonDecision{Question: strings.Replace(q, "BILL-12", "BILL-9", 1), State: store.PersonDecisionAnswered, Answer: 2},
			"acme/shared at 7b6ae48", false},
	}
	for _, c := range cases {
		if got := builtWithout(c.d, "BILL-12", c.m); got != c.want {
			t.Errorf("%s: builtWithout = %v, want %v", c.name, got, c.want)
		}
	}
}
