package app

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/reference"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// The run joiner places a ticket held on the reference check again
// with the pack's reference repos, so the check runs again: a commit the
// clone still lacks holds it with the new check's error, not planned blind.
func TestTheRunJoinerChecksAReferenceHoldAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	r, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "naresh", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	old := "afm could not copy its reference repo: reference repo acme/proto at 0bad0bad: no such ref"
	approved := plan.Derive(nil, []plan.Ticket{{Key: "T-1"}}, nil)
	approved.TakesEpic, approved.HeldTickets = true, []plan.HeldTicket{{Key: "T-4", Reason: old}}
	if err := st.SavePlan(ctx, r.ID, mustJSON(t, approved)); err != nil {
		t.Fatal(err)
	}
	if err := st.ApprovePlan(ctx, r.ID, "naresh"); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	rt := &scriptedRunner{replies: []string{`{"choices": {"size": "S"}, "builds_on": [], "reason": "r"}`}}
	arch, err := plan.NewArchitect(rt, st, plan.ArchitectConfig{RunID: r.ID, Dir: repo})
	if err != nil {
		t.Fatal(err)
	}
	names := planNames{refs: []reference.Repo{{Repo: "acme/proto", Path: gitRepo(t, "acme/proto", "upstream")}}, refRoot: t.TempDir()}
	j, err := newRunJoiner(arch, st, r, cli.RunOptions{Repo: repo, GitHubRepo: "o/r"}, names, approved)
	if err != nil {
		t.Fatal(err)
	}
	got, err := j.Replan(ctx, tracker.Ticket{Key: "T-4", Title: "Reasons", Description: "Reasons from acme/proto at 0bad0bad."}, nil, nil, "")
	if err != nil {
		t.Fatalf("Replan: %v", err)
	}
	why, held := got.Plan.Held("T-4")
	if !held || got.Plan.Planned("T-4") || why == old || !strings.Contains(why, "when it checked at") {
		t.Errorf("T-4 planned %v, held %v with %q; want held with the new check's error and time", got.Plan.Planned("T-4"), held, why)
	}
}
