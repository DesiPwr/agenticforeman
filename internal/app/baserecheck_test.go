package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// searchLog is a search test failing on main on a
// dropped connection after 61 s, in a package DEV-28's merge never touched.
const searchLog = "--- FAIL: TestSearchStatements (61.02s)\n    search_test.go:40: read tcp: connection reset by peer\n" +
	"FAIL\nFAIL\tgithub.com/o/r/internal/search\t61.3s\n"

// unrelatedRed is the repair fixture with main red on a test in a package
// DEV-28's pull request did not change.
func unrelatedRed(t *testing.T) *repairFixture {
	t.Helper()
	f := newRepairFixture(t, fixReply)
	f.prs.set(func(p *fakePRs) {
		p.logs = map[string][]github.FailedCheck{"mh8": {{Name: "test", JobID: 7, Log: searchLog}}}
		p.files = map[int][]string{8: {"internal/billing/invoice.go", "internal/billing/invoice_test.go"}}
	})
	return f
}

func (f *repairFixture) reruns() []int64 {
	f.prs.mu.Lock()
	defer f.prs.mu.Unlock()
	return slices.Clone(f.prs.reruns)
}

// openDecisions are the decisions in the inbox.
func (f *repairFixture) openDecisions(t *testing.T) []api.InboxItem {
	t.Helper()
	items, err := f.b.Inbox(context.Background(), api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	var got []api.InboxItem
	for _, it := range items {
		if it.Kind == "decision" {
			got = append(got, it)
		}
	}
	return got
}

// rerunSteps are the steps on DEV-28's timeline saying what afm's own
// re-run of main did.
func (f *repairFixture) rerunSteps(t *testing.T) []string {
	t.Helper()
	steps, err := f.b.TicketTimeline(context.Background(), api.RunRef(f.run.ID), "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range steps {
		if strings.Contains(s.Title, "main") && s.Kind == "ci_rerun" {
			out = append(out, s.Title+": "+s.Detail)
		}
	}
	return out
}

// Main red after an afm merge on a test whose package the merge did not
// change is re-run once by afm itself, asking no one and no architect;
// once the re-run passes no decision is raised, and the activity says so.
func TestARedMainFromAnUnrelatedTestIsReRunOnceAndCleared(t *testing.T) {
	t.Parallel()
	f := unrelatedRed(t)
	ctx := context.Background()
	f.b.repairBases(ctx)

	if got := f.reruns(); !slices.Equal(got, []int64{7}) {
		t.Fatalf("reruns = %v, want job 7 re-run once by afm", got)
	}
	if got := f.openDecisions(t); len(got) != 0 {
		t.Fatalf("decisions = %+v, want none while the re-run runs", got)
	}
	if n := len(f.arch.asked()); n != 0 {
		t.Errorf("architect asked %d times, want none for an unrelated failure", n)
	}
	// Still running: nothing more happens.
	f.prs.set(func(p *fakePRs) { p.checks = map[string]github.Checks{"mh8": {Total: 3, Pending: 1}} })
	f.b.repairBases(ctx)
	if got := f.reruns(); len(got) != 1 {
		t.Errorf("reruns = %v, want still one", got)
	}

	f.prs.set(func(p *fakePRs) { p.checks = nil })
	f.b.repairBases(ctx)
	if got := f.openDecisions(t); len(got) != 0 {
		t.Errorf("decisions = %+v, want none once the re-run passed", got)
	}
	steps := f.rerunSteps(t)
	if len(steps) != 2 || !strings.Contains(steps[0], "internal/search") || !strings.Contains(steps[1], "passed") {
		t.Errorf("activity = %q, want afm's re-run and that it passed", steps)
	}
	reps, err := readRepairs(ctx, f.st)
	if err != nil || len(reps) != 1 || !reps[0].Ended {
		t.Errorf("repairs = %+v, %v; want one, ended", reps, err)
	}
}

// A re-run that fails again raises the decision, which says a re-run
// already failed and offers none again.
func TestARedMainThatFailsAgainAfterItsReRunRaisesADecision(t *testing.T) {
	t.Parallel()
	f := unrelatedRed(t)
	ctx := context.Background()
	f.b.repairBases(ctx)

	// GitHub still shows the first failure: afm waits for the re-run.
	f.b.repairBases(ctx)
	if got := f.openDecisions(t); len(got) != 0 {
		t.Fatalf("decisions = %+v, want none before the re-run's own result", got)
	}
	f.prs.set(func(p *fakePRs) {
		p.logs = map[string][]github.FailedCheck{"mh8": {{Name: "test", JobID: 9, Log: searchLog}}}
	})
	f.b.repairBases(ctx)
	got := f.openDecisions(t)
	if len(got) != 1 {
		t.Fatalf("decisions = %+v, want one after the re-run failed", got)
	}
	if !strings.Contains(got[0].Text, "a re-run already failed") {
		t.Errorf("decision = %s, want it to say a re-run already failed", got[0].Text)
	}
	if slices.ContainsFunc(got[0].Options, func(o string) bool { return strings.HasPrefix(o, "Re-run") }) {
		t.Errorf("options = %q, want no second re-run offered", got[0].Options)
	}
	if got := f.reruns(); len(got) != 1 {
		t.Errorf("reruns = %v, want only afm's one", got)
	}
	checkDecisionKind(t, f.b, got[0].Decision, store.PersonDecisionOperator)
}

// A failing test in a package the merge changed is the merge's to fix:
// afm re-runs nothing and asks as before.
func TestARedMainFromATestTheMergeTouchedIsNotReRun(t *testing.T) {
	t.Parallel()
	f := unrelatedRed(t)
	f.prs.set(func(p *fakePRs) { p.files = map[int][]string{8: {"internal/search/search.go"}} })
	f.b.repairBases(context.Background())
	if got := f.reruns(); len(got) != 0 {
		t.Errorf("reruns = %v, want none", got)
	}
	if got := f.openDecisions(t); len(got) != 1 || strings.Contains(got[0].Text, "re-run already failed") {
		t.Errorf("decisions = %+v, want the usual one", got)
	}
}

func TestMergeTouches(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		pkg   string
		files []string
		want  bool
	}{
		{"github.com/o/r/internal/search", []string{"internal/billing/a.go"}, false},
		{"github.com/o/r/internal/search", []string{"internal/search/a_test.go"}, true},
		{"github.com/o/r/internal/search", []string{"go.mod"}, true},
		{"github.com/o/r/internal/search", []string{"main.go"}, true},
		{"github.com/o/r/internal/search", []string{"docs/a.md", "internal/searchx/b.go"}, false},
	} {
		if got := mergeTouches(tt.pkg, tt.files); got != tt.want {
			t.Errorf("mergeTouches(%s, %v) = %v, want %v", tt.pkg, tt.files, got, tt.want)
		}
	}
}
