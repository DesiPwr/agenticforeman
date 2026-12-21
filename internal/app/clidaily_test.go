package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// afmSays fails t unless afm exited with want, printing each of says on
// stdout when it succeeds and on stderr when not.
func afmSays(t *testing.T, cmd string, code int, out, errOut string, want int, says ...string) {
	t.Helper()
	said := errOut
	if want == 0 {
		said = out
	}
	for _, s := range says {
		if code != want || !strings.Contains(said, s) {
			t.Fatalf("afm %s = exit %d, stdout %q, stderr %q; want exit %d saying %q", cmd, code, out, errOut, want, s)
		}
	}
}

// From the command line: a project stored with no base takes a
// change to its local-only checks and shows its repo's default branch; a
// base the remote lacks is refused, naming the branch.
func TestAfmProjectSetOnAProjectStoredWithNoBase(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	keepRaw(t, f.st, api.RunOptions{GitHubRepo: "o/r", Repo: cloneOf(t, "master", "dev"), Checks: []string{"make test"}})

	code, out, errOut := runAfm(t, f.b, "project", "set", "afm", "ci_local_only=make e2e")
	afmSays(t, "project set", code, out, errOut, 0)
	code, out, errOut = runAfm(t, f.b, "project", "show", "afm")
	afmSays(t, "project show", code, out, errOut, 0, `"Base": "master"`, "make e2e")

	code, out, errOut = runAfm(t, f.b, "project", "set", "afm", "base=nope")
	afmSays(t, "project set base=nope", code, out, errOut, 1, "nope")
}

// afm plan --approve with an empty --project approves the latest plan of
// the project kept for --github-repo, whatever tracker project it planned,
// and says the run it started.
func TestAfmPlanApproveTakesTheKeptProjectsLatestPlan(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	withPacks(f.backendFixture)
	ctx := context.Background()
	keepRaw(t, f.st, api.RunOptions{GitHubRepo: "o/r", Repo: cloneOf(t, "main"), Base: "main", Checks: []string{"make test"}})
	r := plannedWith(t, f.st, planRunOptions(t), false)

	code, out, errOut := runAfm(t, f.b, "plan", "--approve", "--project", "", "--github-repo", "o/r")
	afmSays(t, "plan --approve", code, out, errOut, 0, fmt.Sprintf("Approved the plan for run %d", r.ID),
		fmt.Sprintf("Started run %d on the server", r.ID))
	if p, err := f.st.GetPlan(ctx, r.ID); err != nil || p.ApprovedBy == "" {
		t.Fatalf("plan of run %d = %+v, %v; want it approved", r.ID, p, err)
	}
	if got := f.started(); len(got) != 1 || got[0].Project != "Next" {
		t.Fatalf("starts = %+v; want run %d's, of Next", got, r.ID)
	}
}

// A plan whose tickets sit in several tracker projects keeps no epic. With
// an older plan of an epic waiting in the same repo, afm plan --show and
// --approve with an empty --project still take the newer plan.
func TestAfmPlanTakesANewerPlanWithNoEpicOverAnOlderOne(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	withPacks(f.backendFixture)
	ctx := context.Background()
	keepRaw(t, f.st, api.RunOptions{GitHubRepo: "o/r", Repo: cloneOf(t, "main"), Base: "main", Checks: []string{"make test"}})
	older := plannedWith(t, f.st, planRunOptions(t), false)
	o := planRunOptions(t)
	o.Project = ""
	newer := plannedRun(t, f.st, "", plan.Ticket{Key: "DEV-60"})
	body, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetPlanStart(ctx, store.PlanStart{RunID: newer.ID, Options: string(body)}); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runAfm(t, f.b, "plan", "--show", "--project", "", "--github-repo", "o/r")
	afmSays(t, "plan --show", code, out, errOut, 0, "DEV-60")
	if strings.Contains(out, "DEV-50") {
		t.Fatalf("afm plan --show showed run %d's plan, not run %d's:\n%s", older.ID, newer.ID, out)
	}

	code, out, errOut = runAfm(t, f.b, "plan", "--approve", "--project", "", "--github-repo", "o/r")
	afmSays(t, "plan --approve", code, out, errOut, 0, fmt.Sprintf("Approved the plan for run %d", newer.ID))
	if p, err := f.st.GetPlan(ctx, newer.ID); err != nil || p.ApprovedBy == "" {
		t.Fatalf("plan of run %d = %+v, %v; want it approved", newer.ID, p, err)
	}
	if p, err := f.st.GetPlan(ctx, older.ID); err != nil || p.ApprovedBy != "" {
		t.Fatalf("plan of run %d = %+v, %v; want it still waiting", older.ID, p, err)
	}
}

// From the command line: a builder's question answered with afm
// reply leaves afm inbox, and afm timeline shows it answered.
func TestAfmReplyAnswersAQuestionInTheInboxAndTimeline(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	q := ask(t, f, "builder-DEV-29", store.KindQuestion, "where is the feature map?")

	code, out, errOut := runAfm(t, f.b, "inbox")
	afmSays(t, "inbox", code, out, errOut, 0, "where is the feature map?")

	code, out, errOut = runAfm(t, f.b, "reply", "--run", fmt.Sprint(f.run.ID), fmt.Sprint(q.ID), "in docs/map.md")
	afmSays(t, "reply", code, out, errOut, 0)

	code, out, errOut = runAfm(t, f.b, "inbox")
	afmSays(t, "inbox", code, out, errOut, 0)
	if strings.Contains(out, "where is the feature map?") {
		t.Fatalf("afm inbox after afm reply still lists the question:\n%s", out)
	}
	code, out, errOut = runAfm(t, f.b, "timeline", "DEV-29")
	afmSays(t, "timeline DEV-29", code, out, errOut, 0, fmt.Sprintf("Question %d answered", q.ID))
}
