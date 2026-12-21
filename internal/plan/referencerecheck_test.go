package plan

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/reference"
)

// gitIn runs git in dir and returns its trimmed output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// laterCommit is a commit made in a copy of the clone at src, which src
// lacks until fetchLater fetches it, as a clone lacks a commit pushed after
// its last fetch.
func laterCommit(t *testing.T, src string) (string, string) {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, filepath.Dir(other), "clone", "-q", src, other)
	writeText(t, filepath.Join(other, "calls", "later.md"), "later\n")
	gitIn(t, other, "add", ".")
	gitIn(t, other, "commit", "-q", "-m", "later")
	return other, gitIn(t, other, "rev-parse", "HEAD")
}

// recheckRig is a run whose reference repo acme/proto lacks the commit
// BILL-12 names, so planning holds BILL-12, and a clock at a known time.
type recheckRig struct {
	planner *Planner
	plan    Plan
	src     string
	other   string
	commit  string
	root    string
	rt      *fakeRunner
	now     time.Time
}

func newRecheckRig(t *testing.T) *recheckRig {
	t.Helper()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	gitRepo(t, repo)
	src, _ := refClone(t)
	other, commit := laterCommit(t, src)
	rr := &recheckRig{src: src, other: other, commit: commit, root: writableAfter(t, t.TempDir()), now: time.Date(2026, 12, 14, 11, 27, 45, 0, time.UTC),
		rt: &fakeRunner{replies: []string{invoiceSurfaces, classify("consumes", "S"), classify("produces", "M")}}}
	p, err := NewPlanner(newArchitect(t, st, r.ID, rr.rt), st, PlannerConfig{RunID: r.ID, Repo: repo,
		References: []reference.Repo{{Repo: "acme/proto", Path: src}}, ReferenceRoot: rr.root,
		Now: func() time.Time { return rr.now }})
	if err != nil {
		t.Fatal(err)
	}
	rr.planner = p
	pl, err := p.Plan(ctx, []Ticket{
		{Key: "BILL-12", Title: "Invoice API", Description: "Reasons from acme/proto at " + commit[:10] + "."},
		{Key: "BILL-13", Title: "Show totals", Description: "Totals."},
	})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if why, held := pl.Held("BILL-12"); !held || !strings.Contains(why, "afm could not copy its reference repo") {
		t.Fatalf("BILL-12 held %v (%q), want held on its reference repo", held, why)
	}
	rr.plan = pl
	return rr
}

// XY-4841: resumed once git fetch brought the missing
// commit into the clone, it was held again a second later with its old
// reason. Placed again, the reference check runs again, and it is planned
// once the check passes.
func TestReplanChecksAReferenceHoldAgainAndPlansItOnceTheCloneHasTheCommit(t *testing.T) {
	t.Parallel()
	rr := newRecheckRig(t)
	gitIn(t, rr.src, "fetch", "-q", rr.other, "main:later")
	out, err := rr.planner.Replan(context.Background(), rr.plan, Ticket{Key: "BILL-12", Title: "Invoice API",
		Description: "Reasons from acme/proto at " + rr.commit[:10] + "."}, "")
	if err != nil {
		t.Fatalf("Replan: %v", err)
	}
	if why, held := out.Held("BILL-12"); held || !out.Planned("BILL-12") {
		t.Fatalf("BILL-12 planned %v, held %v (%q); want planned", out.Planned("BILL-12"), held, why)
	}
	dir := filepath.Join(rr.root, "acme", "proto", rr.commit)
	if last := rr.rt.reqs[len(rr.rt.reqs)-1]; !strings.Contains(last.Prompt, dir) {
		t.Errorf("BILL-12's classification does not state its reference copy at %s:\n%s", dir, last.Prompt)
	}
}

// When the check still fails, the hold says so with the new error and the
// time of the new check, not the earlier hold's text.
func TestReplanOfAReferenceHoldThatStillFailsSaysTheNewCheck(t *testing.T) {
	t.Parallel()
	rr := newRecheckRig(t)
	before, _ := rr.plan.Held("BILL-12")
	rr.now = rr.now.Add(20 * time.Second)
	out, err := rr.planner.Replan(context.Background(), rr.plan, Ticket{Key: "BILL-12", Title: "Invoice API",
		Description: "Reasons from acme/proto at " + rr.commit[:10] + "."}, "")
	if err != nil {
		t.Fatalf("Replan: %v", err)
	}
	why, held := out.Held("BILL-12")
	if !held || out.Planned("BILL-12") {
		t.Fatalf("BILL-12 planned %v, held %v; want held again", out.Planned("BILL-12"), held)
	}
	if why == before || !strings.Contains(why, "2026-12-14T11:28:05Z") || !strings.Contains(why, "no such ref") {
		t.Errorf("held again with %q (was %q), want the new check's error and time", why, before)
	}
	if n := len(out.HeldTickets); n != 1 {
		t.Errorf("held list = %+v, want BILL-12 once", out.HeldTickets)
	}
}

// XY-4720: a decision asked how its builder gets a repo
// the pack does not list, and was answered "Build without it", but the
// ticket was held again with the same reason. Placed again, it is planned
// without that repo and no new question is filed.
func TestReplanOfAnUnlistedReferenceHoldPlansItWithoutAskingAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	gitRepo(t, repo)
	rt := &fakeRunner{replies: []string{invoiceSurfaces, classify("consumes", "S"), classify("produces", "M")}}
	p, err := NewPlanner(newArchitect(t, st, r.ID, rt), st, PlannerConfig{RunID: r.ID, Repo: repo,
		ReferenceRoot: writableAfter(t, t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	desc := "Copy the staging rules from acme/shared at 7b6ae48."
	pl, err := p.Plan(ctx, []Ticket{{Key: "BILL-12", Title: "Invoice API", Description: desc}, {Key: "BILL-13", Title: "Show totals", Description: "Totals."}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if _, held := pl.Held("BILL-12"); !held {
		t.Fatalf("BILL-12 is not held on its unlisted repo: %+v", pl.HeldTickets)
	}
	ds, err := st.TicketPersonDecisions(ctx, "BILL-12")
	if err != nil || len(ds) != 1 {
		t.Fatalf("questions on BILL-12 = %+v, %v; want one", ds, err)
	}
	if _, err := decision.Answer(ctx, st, ds[0].ID, "2", "", "naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	out, err := p.Replan(ctx, pl, Ticket{Key: "BILL-12", Title: "Invoice API", Description: desc}, "")
	if err != nil {
		t.Fatalf("Replan: %v", err)
	}
	if why, held := out.Held("BILL-12"); held || !out.Planned("BILL-12") {
		t.Fatalf("BILL-12 planned %v, held %v (%q); want planned without the repo", out.Planned("BILL-12"), held, why)
	}
	if ds, _ := st.TicketPersonDecisions(ctx, "BILL-12"); len(ds) != 1 {
		t.Errorf("questions on BILL-12 = %d, want no new one", len(ds))
	}
}

// A hold from the reference check is told apart from any other, in plans
// saved before holds were marked by their reasons.
func TestHeldOnReference(t *testing.T) {
	t.Parallel()
	cases := []struct {
		h    HeldTicket
		want bool
	}{
		{HeldTicket{Key: "A", Reference: true, Reason: "x"}, true},
		{HeldTicket{Key: "A", Reason: "it reads acme/x at 7b6ae48, which the pack does not list as a reference repo, so a person was asked (decision 60)"}, true},
		{HeldTicket{Key: "A", Reason: "afm could not copy its reference repo: reference repo acme/x at 6f7328d87c: no such ref"}, true},
		{HeldTicket{Key: "A", Reason: "the architect could not classify it, so a person was asked"}, false},
	}
	for _, c := range cases {
		p := Plan{HeldTickets: []HeldTicket{c.h}}
		if got := p.HeldOnReference("A"); got != c.want {
			t.Errorf("HeldOnReference(%+v) = %v, want %v", c.h, got, c.want)
		}
		if p.HeldOnReference("B") {
			t.Error("HeldOnReference of a ticket not held = true")
		}
	}
}
